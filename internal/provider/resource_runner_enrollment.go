// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.Resource                = (*runnerEnrollmentResource)(nil)
	_ resource.ResourceWithConfigure   = (*runnerEnrollmentResource)(nil)
	_ resource.ResourceWithImportState = (*runnerEnrollmentResource)(nil)
)

const (
	runnerStateRevoked = "revoked"
	workKindJobs       = "jobs"
	inFlightCancel     = "cancel"
)

var inFlightPolicies = []string{inFlightCancel, "allow_current"}

var (
	runnerKinds     = []string{"local", "cloud", "customer-edge", "gpu", "sandbox", "ci", "mcp-external"}
	runnerWorkKinds = []string{workKindJobs, "processes"}
	environmentSlug = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// setElementsValidator refuses, at plan time, an element `accepts` does not
// take: a replacement revokes the runner before a refused create is seen.
type setElementsValidator struct {
	what    string
	accepts func(string) bool
}

func (v setElementsValidator) Description(context.Context) string {
	return "every element must be " + v.what
}

func (v setElementsValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v setElementsValidator) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for _, element := range req.ConfigValue.Elements() {
		s, ok := element.(types.String)
		if !ok || s.IsUnknown() || v.accepts(s.ValueString()) {
			continue
		}
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value",
			fmt.Sprintf("Every element must be %s; got %q.", v.what, s.ValueString()))
	}
}

func elementsOneOf(allowed []string) setElementsValidator {
	return setElementsValidator{
		what:    "one of " + strings.Join(allowed, ", "),
		accepts: func(s string) bool { return slices.Contains(allowed, s) },
	}
}

// A destroy waits for the runner to be revoked: its name is free only then.
const (
	runnerDrainWait = 5 * time.Minute
	runnerDrainPoll = 5 * time.Second
)

// setSizeOneValidator refuses a set that does not hold exactly one element.
type setSizeOneValidator struct{}

func (setSizeOneValidator) Description(context.Context) string {
	return "set must have exactly 1 element"
}

func (v setSizeOneValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (setSizeOneValidator) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if n := len(req.ConfigValue.Elements()); n != 1 {
		resp.Diagnostics.AddAttributeError(req.Path, "Exactly one entry",
			fmt.Sprintf("The set must hold exactly 1 element; got %d.", n))
	}
}

type runnerEnrollmentResource struct {
	client *client.Client
	// wait and poll bound a destroy; zero takes runnerDrainWait and runnerDrainPoll.
	wait, poll time.Duration
}

// NewRunnerEnrollmentResource is the factory registered with the provider.
func NewRunnerEnrollmentResource() resource.Resource {
	return &runnerEnrollmentResource{}
}

type runnerEnrollmentModel struct {
	ID                    types.String `tfsdk:"id"`
	ExecutionTargetID     types.String `tfsdk:"execution_target_id"`
	Name                  types.String `tfsdk:"name"`
	AllowedEnvironmentIDs types.Set    `tfsdk:"allowed_environment_ids"`
	MaxTrustTier          types.String `tfsdk:"max_trust_tier"`
	AllowedLocalities     types.Set    `tfsdk:"allowed_localities"`
	AllowedKinds          types.Set    `tfsdk:"allowed_kinds"`
	WorkKinds             types.Set    `tfsdk:"work_kinds"`
	InFlightPolicy        types.String `tfsdk:"in_flight_policy"`
	ObservedState         types.String `tfsdk:"observed_state"`
	ClaimExpired          types.Bool   `tfsdk:"claim_expired"`
}

func (r *runnerEnrollmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_runner_enrollment"
}

// The list does not state every setting of a runner. An import leaves those
// null, and a null that the configuration then states is no replacement.
const replaceStatedDescription = "Requires replacement when a stated value changes."

func replaceStatedString() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull()
		}, replaceStatedDescription, replaceStatedDescription)
}

func replaceStatedSet() planmodifier.Set {
	return setplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.SetRequest, resp *setplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull()
		}, replaceStatedDescription, replaceStatedDescription)
}

func (r *runnerEnrollmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A runner enrolled on a place to run, through biome-host-api. With the provider's `org` it uses " +
			"the organization's routes; without it the platform's, which only a person may use. It needs " +
			"`api_base_url`. The one-time code that pairs the machine never enters Terraform: after the create a " +
			"person fetches it (\"new code\" on the runner). The service has no change of a runner, so every " +
			"attribute replaces it. Destroying drains the runner and waits for it to be revoked. A runner that the " +
			"list of its place does not hold is an error and stays in state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The id the service minted.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"execution_target_id": schema.StringAttribute{
				Required:      true,
				Description:   "The id of the place the runner serves.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Required:      true,
				Description:   "The runner's name, unique among the runners that are not revoked.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"allowed_environment_ids": schema.SetAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "The environments it may work for, as slugs; at least one.",
				Validators: []validator.Set{setMinOneValidator{}, setElementsValidator{
					what: "an environment slug", accepts: environmentSlug.MatchString,
				}},
				PlanModifiers: []planmodifier.Set{replaceStatedSet()},
			},
			"max_trust_tier": schema.StringAttribute{
				Required:      true,
				Description:   "The highest trust tier it takes. One of " + strings.Join(runnerTrustTiers, ", ") + ".",
				Validators:    []validator.String{stringOneOfValidator{allowed: runnerTrustTiers}},
				PlanModifiers: []planmodifier.String{replaceStatedString()},
			},
			"allowed_localities": schema.SetAttribute{
				Required:      true,
				ElementType:   types.StringType,
				Description:   "Where it is: exactly one of " + strings.Join(runnerLocalities, ", ") + ".",
				Validators:    []validator.Set{setSizeOneValidator{}, elementsOneOf(runnerLocalities)},
				PlanModifiers: []planmodifier.Set{replaceStatedSet()},
			},
			"allowed_kinds": schema.SetAttribute{
				Required:      true,
				ElementType:   types.StringType,
				Description:   "The kind of runner: exactly one of " + strings.Join(runnerKinds, ", ") + ".",
				Validators:    []validator.Set{setSizeOneValidator{}, elementsOneOf(runnerKinds)},
				PlanModifiers: []planmodifier.Set{replaceStatedSet()},
			},
			"work_kinds": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Default: setdefault.StaticValue(types.SetValueMust(types.StringType,
					[]attr.Value{types.StringValue(workKindJobs)})),
				Description:   "What it runs: `jobs` (default) and `processes`.",
				Validators:    []validator.Set{setMinOneValidator{}, elementsOneOf(runnerWorkKinds)},
				PlanModifiers: []planmodifier.Set{setplanmodifier.RequiresReplace()},
			},
			"in_flight_policy": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString(inFlightCancel),
				Description:   "What happens to running work on revocation: `cancel` (default) or `allow_current`.",
				Validators:    []validator.String{stringOneOfValidator{allowed: inFlightPolicies}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"observed_state": schema.StringAttribute{
				Computed:    true,
				Description: "The state the service reports, such as `pending_claim` or `active`.",
			},
			"claim_expired": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the one-time code ran out before the machine paired.",
			},
		},
	}
}

func (r *runnerEnrollmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, operatorScoped, &resp.Diagnostics)
}

// apply sets the model from the runner as the service answers it. A setting the
// answer does not state keeps the value the model holds.
func (m *runnerEnrollmentModel) apply(e *client.RunnerEnrollment) {
	m.ID = types.StringValue(e.ID)
	m.ExecutionTargetID = types.StringValue(e.ExecutionTargetID)
	if name := e.Name; name != "" {
		m.Name = types.StringValue(name)
	} else if e.HostName != "" {
		m.Name = types.StringValue(e.HostName)
	}
	stated := func(into *types.Set, values []string) {
		if len(values) == 0 {
			return
		}
		elements := make([]attr.Value, len(values))
		for i, v := range values {
			elements[i] = types.StringValue(v)
		}
		*into = types.SetValueMust(types.StringType, elements)
	}
	stated(&m.AllowedEnvironmentIDs, e.AllowedEnvironmentIDs)
	stated(&m.AllowedLocalities, e.AllowedLocalities)
	stated(&m.AllowedKinds, e.AllowedKinds)
	if e.MaxTrustTier != "" {
		m.MaxTrustTier = types.StringValue(e.MaxTrustTier)
	}
	// The service leaves the work kinds out when a runner only runs jobs.
	workKinds := e.WorkKinds
	if len(workKinds) == 0 {
		workKinds = []string{workKindJobs}
	}
	stated(&m.WorkKinds, workKinds)
	if e.InFlightPolicy != "" {
		m.InFlightPolicy = types.StringValue(e.InFlightPolicy)
	}
	m.ObservedState = types.StringValue(e.ObservedState)
	m.ClaimExpired = types.BoolValue(e.ClaimExpired)
}

func findRunner(ctx context.Context, c *client.Client, targetID, id string) (*client.RunnerEnrollment, error) {
	runners, err := c.ListRunnerEnrollments(ctx, targetID)
	if err != nil {
		return nil, err
	}
	for i := range runners {
		if runners[i].ID == id {
			return &runners[i], nil
		}
	}
	return nil, nil
}

// addAbsentRunner reports a runner that the list of its place does not hold. It
// does not mean the runner is gone: the list keeps revoked runners, and is empty
// for a place outside the scope asked in. note, when stated, opens the detail.
func (r *runnerEnrollmentResource) addAbsentRunner(diags *diag.Diagnostics, targetID, id, note string) {
	scope := "the platform (it has no `org`)"
	if r.client.HasOrg() {
		scope = "the organization " + r.client.Org()
	}
	diags.AddError("The runner "+id+" is not listed on its place",
		fmt.Sprintf("%sThe service does not list the runner %s on the place %s. The provider asked as %s. Nothing "+
			"was changed in state. The likely reason is a provider configured for another organization or for "+
			"none. If the runner is really gone, a person runs `terraform state rm <address>`.",
			note, id, targetID, scope))
}

func (r *runnerEnrollmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan runnerEnrollmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.CreateRunnerEnrollment{
		Name:           plan.Name.ValueString(),
		MaxTrustTier:   plan.MaxTrustTier.ValueString(),
		InFlightPolicy: plan.InFlightPolicy.ValueString(),
	}
	for _, s := range []struct {
		from types.Set
		to   *[]string
	}{
		{plan.AllowedEnvironmentIDs, &body.AllowedEnvironmentIDs},
		{plan.AllowedLocalities, &body.AllowedLocalities},
		{plan.AllowedKinds, &body.AllowedKinds},
		{plan.WorkKinds, &body.WorkKinds},
	} {
		resp.Diagnostics.Append(s.from.ElementsAs(ctx, s.to, false)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateRunnerEnrollment(ctx, plan.ExecutionTargetID.ValueString(), body)
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Code == client.CodeRunnerNameInUse {
		resp.Diagnostics.AddError("The runner name "+body.Name+" is taken",
			"A runner that is not revoked holds it. An earlier create whose answer was lost may have enrolled it: "+
				"import that runner, or drain it, and apply again. The API refused the request: "+apiErr.Error())
		return
	}
	if err != nil {
		addPlaceError(&resp.Diagnostics, !r.client.HasOrg(), err, "Failed to enroll the runner "+body.Name)
		return
	}
	plan.apply(created)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.AddWarning("A person fetches the runner's code",
		fmt.Sprintf("The runner %s is enrolled and waits for its machine. A person gets the one-time code in Xema with "+
			"\"new code\" on the runner and pairs the machine with it; Terraform never receives it.", body.Name))
}

func (r *runnerEnrollmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state runnerEnrollmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := findRunner(ctx, r.client, state.ExecutionTargetID.ValueString(), state.ID.ValueString())
	if err != nil {
		addPlaceError(&resp.Diagnostics, !r.client.HasOrg(), err, "Failed to read the runner "+state.ID.ValueString())
		return
	}
	if found == nil {
		r.addAbsentRunner(&resp.Diagnostics, state.ExecutionTargetID.ValueString(), state.ID.ValueString(), "")
		return
	}
	if found.ObservedState == runnerStateRevoked {
		resp.State.RemoveResource(ctx)
		return
	}
	state.apply(found)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is planned only when a setting the list does not state is first
// declared after an import: it records the declared value and changes nothing.
func (r *runnerEnrollmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state runnerEnrollmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := findRunner(ctx, r.client, plan.ExecutionTargetID.ValueString(), plan.ID.ValueString())
	if err != nil {
		addPlaceError(&resp.Diagnostics, !r.client.HasOrg(), err, "Failed to read the runner "+plan.ID.ValueString())
		return
	}
	if found == nil {
		r.addAbsentRunner(&resp.Diagnostics, plan.ExecutionTargetID.ValueString(), plan.ID.ValueString(), "")
		return
	}
	plan.apply(found)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if state.AllowedEnvironmentIDs.IsNull() || state.MaxTrustTier.IsNull() ||
		state.AllowedLocalities.IsNull() || state.AllowedKinds.IsNull() {
		resp.Diagnostics.AddWarning("The recorded settings of the runner are not confirmed",
			"The service does not state the environments, trust tier, localities and kinds of the runner "+
				plan.Name.ValueString()+", so the declared values are recorded without being compared. The runner may "+
				"hold wider ones; replace it to make them certain.")
	}
}

// Delete drains the runner and waits for its revocation, since its name is free
// only then. It stays in state when that does not come in time.
func (r *runnerEnrollmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state runnerEnrollmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	targetID, id := state.ExecutionTargetID.ValueString(), state.ID.ValueString()
	if err := r.client.DrainRunnerEnrollment(ctx, targetID, id); err != nil {
		var apiErr *client.APIError
		// A 404 ends the resource only when the list shows the runner revoked.
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			found, readErr := findRunner(ctx, r.client, targetID, id)
			if readErr == nil && found == nil {
				r.addAbsentRunner(&resp.Diagnostics, targetID, id, "")
				return
			}
			if readErr == nil && found.ObservedState == runnerStateRevoked {
				return
			}
		}
		addPlaceError(&resp.Diagnostics, !r.client.HasOrg(), err, "Failed to drain the runner "+state.Name.ValueString())
		return
	}
	r.awaitRevoked(ctx, targetID, id, state.Name.ValueString(), &resp.Diagnostics)
}

func (r *runnerEnrollmentResource) awaitRevoked(ctx context.Context, targetID, id, name string, diags *diag.Diagnostics) {
	wait, poll := r.wait, r.poll
	if wait == 0 {
		wait = runnerDrainWait
	}
	if poll == 0 {
		poll = runnerDrainPoll
	}
	deadline := time.Now().Add(wait)
	for {
		found, err := findRunner(ctx, r.client, targetID, id)
		if err != nil {
			addPlaceError(diags, !r.client.HasOrg(), err, "Failed to read the runner "+name)
			return
		}
		if found == nil {
			r.addAbsentRunner(diags, targetID, id, "The drain was asked for, but its end cannot be confirmed. ")
			return
		}
		if found.ObservedState == runnerStateRevoked {
			return
		}
		if time.Now().After(deadline) {
			// The two scopes end a runner whose machine is gone by different acts.
			act := "confirms that with \"confirm the machine is gone\""
			if !r.client.HasOrg() {
				act = "revokes it with \"revoke\""
			}
			diags.AddError("The runner "+name+" is draining but not yet revoked",
				fmt.Sprintf("Its state is %s after %s. It stays in state, and its name stays taken. If the machine "+
					"no longer exists, a person %s on the runner; then destroy again.", found.ObservedState, wait, act))
			return
		}
		select {
		case <-ctx.Done():
			diags.AddError("Stopped waiting for the runner "+name, ctx.Err().Error())
			return
		case <-time.After(poll):
		}
	}
}

// ImportState takes `<target id>/<enrollment id>`.
func (r *runnerEnrollmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	targetID, id, ok := strings.Cut(req.ID, "/")
	if !ok || targetID == "" || id == "" || strings.Contains(id, "/") {
		resp.Diagnostics.AddError("Invalid import id",
			fmt.Sprintf("The import id must be `<place id>/<enrollment id>`; got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("execution_target_id"), targetID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
