// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.Resource                = (*executionTargetResource)(nil)
	_ resource.ResourceWithConfigure   = (*executionTargetResource)(nil)
	_ resource.ResourceWithImportState = (*executionTargetResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*executionTargetResource)(nil)
)

// An organization's place states who operates it. The provider sends these two
// values on create and shows what the service stored.
//
// Deprecated: goes when the service no longer needs the two fields.
const (
	orgPlaceOperatorKind       = "organization_external"
	orgPlaceCredentialDelivery = "one_time_exchange"
)

const (
	spaceKindOrg    = "org"
	spaceKindSystem = "system"

	// The states of a runner in which it works.
	runnerStateActive   = "active"
	runnerStateRotating = "rotating"

	placeStatusProvisioning = "provisioning"
	placeStatusActive       = "active"
	placeStatusDraining     = "draining"
	placeStatusRevoked      = "revoked"
)

var (
	runtimeIsolationLevels = []string{"none", "process", "container", "vm"}
	runnerLocalities       = []string{"cloud", "customer-private", "gpu"}
	runnerTrustTiers       = []string{"untrusted", "verified", "trusted", "system"}
	dataClassifications    = []string{"public", "internal", "confidential", "secret", "regulated"}
)

const platformPlacesSummary = "Platform places are not offered yet"

const platformPlacesDetail = "The server does not offer platform places yet. Set the provider `org` (or XEMA_ORG) " +
	"to manage an organization's place."

type executionTargetResource struct {
	client *client.Client
}

// NewExecutionTargetResource is the factory registered with the provider.
func NewExecutionTargetResource() resource.Resource {
	return &executionTargetResource{}
}

type executionTargetModel struct {
	ID                    types.String `tfsdk:"id"`
	Slug                  types.String `tfsdk:"slug"`
	DisplayName           types.String `tfsdk:"display_name"`
	Isolation             types.String `tfsdk:"isolation"`
	Locality              types.String `tfsdk:"locality"`
	MinTrustTier          types.String `tfsdk:"min_trust_tier"`
	MaxTrustTier          types.String `tfsdk:"max_trust_tier"`
	AllowedLocalities     types.Set    `tfsdk:"allowed_localities"`
	Labels                types.Map    `tfsdk:"labels"`
	MaxDataClassification types.String `tfsdk:"max_data_classification"`
	IsDefault             types.Bool   `tfsdk:"is_default"`
	Draining              types.Bool   `tfsdk:"draining"`
	Status                types.String `tfsdk:"status"`
	OwnerSpaceKind        types.String `tfsdk:"owner_space_kind"`
	OperatorKind          types.String `tfsdk:"operator_kind"`
	CredentialDelivery    types.String `tfsdk:"credential_delivery"`
	OrgID                 types.String `tfsdk:"org_id"`
}

func (r *executionTargetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_execution_target"
}

func (r *executionTargetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	oneOf := func(description string, allowed []string) schema.StringAttribute {
		return schema.StringAttribute{
			Required:    true,
			Description: description + " One of " + strings.Join(allowed, ", ") + ".",
			Validators:  []validator.String{stringOneOfValidator{allowed: allowed}},
		}
	}
	resp.Schema = schema.Schema{
		Description: "A place to run (execution target) of the provider's organization, through biome-host-api. It " +
			"needs the provider's `api_base_url` and `org`; platform places are not offered by the server yet. The " +
			"service decides who may manage it; a machine login needs a custom role naming the exact operations. " +
			"Destroying the resource retires the place, which the service refuses while anything uses it: nothing " +
			"changes then and the place stays in state. Nothing is drained for you; set `draining = true`, apply, " +
			"and destroy once the place is empty. A place that reads `revoked`, retired or shut, is final: it stays " +
			"in state, no plan changes it or turns it on again, and destroying it changes nothing. A taken slug, a " +
			"retired place's included, is never taken over by a create: import it. Declare `is_default = true` on " +
			"at most one place of the organization.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The id the service minted.",
				PlanModifiers: keep,
			},
			"slug": schema.StringAttribute{
				Required:      true,
				Description:   "The place's name, unique in the organization; the import id. A change replaces the place.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"display_name": schema.StringAttribute{
				Required:    true,
				Description: "The name shown to people.",
			},
			"isolation":      oneOf("How runs are kept apart.", runtimeIsolationLevels),
			"locality":       oneOf("Where the place is.", runnerLocalities),
			"min_trust_tier": oneOf("The lowest trust tier it takes.", runnerTrustTiers),
			"max_trust_tier": oneOf("The highest trust tier it takes.", runnerTrustTiers),
			"allowed_localities": schema.SetAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "The localities it admits; at least one of " + strings.Join(runnerLocalities, ", ") + ".",
				Validators:  []validator.Set{setMinOneValidator{}, elementsOneOf(runnerLocalities)},
			},
			"labels": schema.MapAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Default:     mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
				Description: "Labels of the place. The whole map is managed.",
			},
			"max_data_classification": schema.StringAttribute{
				Optional: true,
				Description: "The most sensitive data it takes, one of " + strings.Join(dataClassifications, ", ") +
					"; unset for no stated maximum.",
				Validators: []validator.String{stringOneOfValidator{allowed: dataClassifications}},
			},
			"is_default": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Description: "Whether it is the organization's default place. Unset means not managed here: moving " +
					"the default to another place then shows no change.",
			},
			"draining": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether the place takes no new work.",
			},
			"status": schema.StringAttribute{
				Computed:    true,
				Description: "`provisioning`, `active`, `draining`, `failed` or `revoked`, as the service reports it.",
			},
			"org_id": orgIDAttribute(),
			"owner_space_kind": schema.StringAttribute{
				Computed:      true,
				Description:   "The owner tier of the place, `org`.",
				PlanModifiers: keep,
			},
			"operator_kind": schema.StringAttribute{
				Computed:      true,
				Description:   "Who operates the place, as the organization's place states it.",
				PlanModifiers: keep,
			},
			"credential_delivery": schema.StringAttribute{
				Computed:      true,
				Description:   "How a runner of the place receives its credential.",
				PlanModifiers: keep,
			},
		},
	}
}

func (r *executionTargetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, operatorScoped, &resp.Diagnostics)
}

// orgPlace reports whether the provider acts in an organization; without one
// the place would be a platform place, which is refused.
func orgPlace(c *client.Client, diags *diag.Diagnostics) bool {
	if c.HasOrg() {
		return true
	}
	diags.AddError(platformPlacesSummary, platformPlacesDetail)
	return false
}

// ModifyPlan refuses a platform place at plan time, and plans no change to a
// revoked place: Terraform never undoes a person's act. A new slug still
// replaces it. A maximum not yet known, or set or unset on one side only, stays
// planned: core refuses a planned value that is neither the configuration's nor, with both
// set, the prior one.
func (r *executionTargetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !req.Plan.Raw.IsNull() && r.client != nil && !orgPlace(r.client, &resp.Diagnostics) {
		return
	}
	if req.State.Raw.IsNull() {
		return
	}
	var state executionTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || state.Status.ValueString() != placeStatusRevoked {
		return
	}
	if !req.Plan.Raw.IsNull() {
		var plan executionTargetModel
		resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
		if resp.Diagnostics.HasError() || !plan.Slug.Equal(state.Slug) {
			return
		}
		resp.Plan.Raw = req.State.Raw
		// An unknown one may still resolve to none.
		if plan.MaxDataClassification.IsUnknown() ||
			plan.MaxDataClassification.IsNull() != state.MaxDataClassification.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("max_data_classification"),
				plan.MaxDataClassification)...)
		}
	}
	slug := state.Slug.ValueString()
	resp.Diagnostics.AddWarning("The place "+slug+" is retired in Xema",
		"Its status is revoked: Terraform does not turn it on again or change it, and what the configuration "+
			"states differently is not applied. A person turns it on in Xema ("+reopenHow(slug)+"), or take it out "+
			"of the configuration (`terraform state rm <address>`, or destroy it, which changes nothing in Xema).")
}

// apply sets the model from the place as the service holds it.
func (m *executionTargetModel) apply(t *client.ExecutionTarget) {
	m.ID = types.StringValue(t.ID)
	m.Slug = types.StringValue(t.Slug)
	m.DisplayName = types.StringValue(t.DisplayName)
	m.Isolation = types.StringValue(t.Isolation)
	m.Locality = types.StringValue(t.Locality)
	m.MinTrustTier = types.StringValue(t.MinTrustTier)
	m.MaxTrustTier = types.StringValue(t.MaxTrustTier)
	localities := make([]attr.Value, len(t.AllowedLocalities))
	for i, l := range t.AllowedLocalities {
		localities[i] = types.StringValue(l)
	}
	m.AllowedLocalities = types.SetValueMust(types.StringType, localities)
	labels := make(map[string]attr.Value, len(t.Labels))
	for k, v := range t.Labels {
		labels[k] = types.StringValue(v)
	}
	m.Labels = types.MapValueMust(types.StringType, labels)
	m.MaxDataClassification = types.StringNull()
	if t.MaxDataClassification != nil {
		m.MaxDataClassification = types.StringValue(*t.MaxDataClassification)
	}
	m.IsDefault = types.BoolValue(t.IsDefault)
	m.Draining = types.BoolValue(t.Status == placeStatusDraining)
	m.Status = types.StringValue(t.Status)
	m.OwnerSpaceKind = types.StringValue(t.OwnerSpaceKind)
	m.OperatorKind = types.StringValue(t.OperatorKind)
	m.CredentialDelivery = types.StringValue(t.CredentialDelivery)
}

// settings are the request fields of the attributes that differ from prior, or
// of every attribute when prior is nil. `status` is not one of them.
func (m executionTargetModel) settings(ctx context.Context, prior *executionTargetModel, diags *diag.Diagnostics) map[string]any {
	body := map[string]any{}
	changed := func(now, was attr.Value) bool { return prior == nil || !now.Equal(was) }
	var before executionTargetModel
	if prior != nil {
		before = *prior
	}
	for _, f := range []struct {
		name     string
		now, was types.String
	}{
		{"displayName", m.DisplayName, before.DisplayName},
		{"isolation", m.Isolation, before.Isolation},
		{"locality", m.Locality, before.Locality},
		{"minTrustTier", m.MinTrustTier, before.MinTrustTier},
		{"maxTrustTier", m.MaxTrustTier, before.MaxTrustTier},
	} {
		if changed(f.now, f.was) {
			body[f.name] = f.now.ValueString()
		}
	}
	if changed(m.AllowedLocalities, before.AllowedLocalities) {
		var localities []string
		diags.Append(m.AllowedLocalities.ElementsAs(ctx, &localities, false)...)
		body["allowedLocalities"] = localities
	}
	if changed(m.Labels, before.Labels) {
		labels := map[string]string{}
		diags.Append(m.Labels.ElementsAs(ctx, &labels, false)...)
		body["labels"] = labels
	}
	if changed(m.MaxDataClassification, before.MaxDataClassification) {
		// null clears the maximum.
		if m.MaxDataClassification.IsNull() {
			body["maxDataClassification"] = nil
		} else {
			body["maxDataClassification"] = m.MaxDataClassification.ValueString()
		}
	}
	if !m.IsDefault.IsNull() && !m.IsDefault.IsUnknown() && changed(m.IsDefault, before.IsDefault) {
		body["isDefault"] = m.IsDefault.ValueBool()
	}
	return body
}

// findPlace returns the place of the given owner tier with slug, nil when the
// list holds none.
func findPlace(ctx context.Context, c *client.Client, slug, ownerKind string) (*client.ExecutionTarget, error) {
	places, err := c.ListExecutionTargets(ctx)
	if err != nil {
		return nil, err
	}
	for i := range places {
		if places[i].Slug == slug && places[i].OwnerSpaceKind == ownerKind {
			return &places[i], nil
		}
	}
	return nil, nil
}

// hasWorkingRunner reports whether a runner of the place is active, or
// rotating its credential.
func (r *executionTargetResource) hasWorkingRunner(ctx context.Context, targetID string) (bool, error) {
	runners, err := r.client.ListRunnerEnrollments(ctx, targetID)
	if err != nil {
		return false, err
	}
	for _, e := range runners {
		if e.ObservedState == runnerStateActive || e.ObservedState == runnerStateRotating {
			return true, nil
		}
	}
	return false, nil
}

// resumedStatus is the status a place that stops draining returns to: active
// once a runner is working, else provisioning, from which the first claim makes
// it active.
func (r *executionTargetResource) resumedStatus(ctx context.Context, targetID string) (string, error) {
	working, err := r.hasWorkingRunner(ctx, targetID)
	if err != nil || !working {
		return placeStatusProvisioning, err
	}
	return placeStatusActive, nil
}

func (r *executionTargetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan executionTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !orgPlace(r.client, &resp.Diagnostics) {
		return
	}
	body := plan.settings(ctx, nil, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.MaxDataClassification.IsNull() {
		delete(body, "maxDataClassification")
	}
	slug := plan.Slug.ValueString()
	body["slug"] = slug
	body["ownerSpaceKind"] = spaceKindOrg
	body["operatorKind"] = orgPlaceOperatorKind
	body["credentialDelivery"] = orgPlaceCredentialDelivery
	place, err := r.client.CreateExecutionTarget(ctx, body)
	var apiErr *client.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.Code == client.CodeExecutionTargetExists:
		r.refuseTaken(ctx, slug, apiErr, &resp.Diagnostics)
		return
	case err != nil:
		addPlaceActError(&resp.Diagnostics, err, "Failed to create the place "+slug, machineLoginWrite)
		return
	}
	if plan.Draining.ValueBool() {
		drained, err := r.client.UpdateExecutionTarget(ctx, slug, map[string]any{"status": placeStatusDraining})
		if err != nil {
			// The place exists: keep it in state.
			plan.apply(place)
			plan.OrgID = types.StringValue(r.client.Org())
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			addDrainFailedAtCreate(&resp.Diagnostics, err, slug)
			return
		}
		place = drained
	}
	plan.apply(place)
	plan.OrgID = types.StringValue(r.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// addDrainFailedAtCreate reports a place that was created and could not be
// drained. Terraform marks it tainted, and the replacement that follows would
// retire it for good, so the error says how to keep it.
func addDrainFailedAtCreate(diags *diag.Diagnostics, err error, slug string) {
	var refusal diag.Diagnostics
	summary := "Created the place " + slug + ", but it is not draining"
	addPlaceActError(&refusal, err, summary, machineLoginWrite)
	diags.AddError(summary, refusal.Errors()[0].Detail()+"\nTo keep the place, run `terraform untaint <address>`, then "+
		"apply again, which drains it. Do not apply without that: Terraform marked the place tainted, so the apply "+
		"would replace it, which shuts it for good, and only a person can turn it on again.")
}

// reopenHow says how a person puts a revoked place back in service.
func reopenHow(slug string) string {
	return "someone who may manage it sends PATCH /execution-targets/" + slug +
		` to biome-host-api with {"status":"` + placeStatusProvisioning + `"}`
}

// refuseTaken answers a create of a slug that is taken. The place is left
// alone: it may be shut, or in use, on purpose.
func (r *executionTargetResource) refuseTaken(ctx context.Context, slug string, refused *client.APIError, diags *diag.Diagnostics) {
	summary := "Failed to create the place " + slug
	place, err := findPlace(ctx, r.client, slug, spaceKindOrg)
	switch {
	case err != nil:
		addPlaceError(diags, false, err, summary)
	case place == nil:
		addPlaceError(diags, false, refused, summary)
	case place.Status == placeStatusRevoked:
		diags.AddError("The place "+slug+" is retired in Xema",
			fmt.Sprintf("Its state is revoked, and Terraform does not turn it on again. A person turns it on in Xema "+
				"(%s), then import it: terraform import <address> %s. Or choose a new slug.", reopenHow(slug), slug))
	default:
		diags.AddError("The place "+slug+" already exists",
			fmt.Sprintf("Its state is %s. Somebody may have shut it on purpose, and Terraform does not undo that by "+
				"itself. To manage it, import it: terraform import <address> %s", place.Status, slug))
	}
}

func (r *executionTargetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state executionTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !orgPlace(r.client, &resp.Diagnostics) ||
		!sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	slug := state.Slug.ValueString()
	place, err := findPlace(ctx, r.client, slug, spaceKindOrg)
	if err != nil {
		addPlaceError(&resp.Diagnostics, false, err, "Failed to read the place "+slug)
		return
	}
	if place == nil {
		addAbsent(r.client, &resp.Diagnostics, "the place "+slug)
		return
	}
	state.apply(place)
	state.OrgID = types.StringValue(r.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update sends only the attributes that changed: the service has no
// precondition, so an unchanged one must not overwrite what someone else set.
func (r *executionTargetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state executionTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !orgPlace(r.client, &resp.Diagnostics) ||
		!sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	slug := plan.Slug.ValueString()
	// The plan may be older than a revoke: read the place before changing it.
	place, err := findPlace(ctx, r.client, slug, spaceKindOrg)
	if err != nil {
		addPlaceError(&resp.Diagnostics, false, err, "Failed to read the place "+slug)
		return
	}
	if place == nil {
		addAbsent(r.client, &resp.Diagnostics, "the place "+slug)
		return
	}
	retired := place.Status == placeStatusRevoked
	switch {
	case state.Status.ValueString() == placeStatusRevoked && retired:
		// Only ModifyPlan's maximum is planned here. The result must be the
		// plan; the next read shows the service's value again.
		resp.Diagnostics.AddWarning("The place "+slug+" is retired in Xema",
			"Its maximum data classification was not applied. A person turns it on in Xema ("+reopenHow(slug)+
				"), then apply again.")
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	case state.Status.ValueString() == placeStatusRevoked:
		// Going on would return other values than the planned ones.
		resp.Diagnostics.AddError("The place "+slug+" is no longer retired",
			"It was turned on after the plan was made. Nothing was changed: plan again.")
		return
	case retired:
		resp.Diagnostics.AddError("The place "+slug+" is retired in Xema",
			"It was revoked after the plan was made. Nothing was changed: plan again.")
		return
	}
	body := plan.settings(ctx, &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Draining.Equal(state.Draining) {
		status := placeStatusDraining
		if !plan.Draining.ValueBool() {
			if status, err = r.resumedStatus(ctx, state.ID.ValueString()); err != nil {
				addPlaceError(&resp.Diagnostics, false, err, "Failed to read the runners of the place "+slug)
				return
			}
		}
		body["status"] = status
	}
	if len(body) > 0 {
		if place, err = r.client.UpdateExecutionTarget(ctx, slug, body); err != nil {
			addPlaceActError(&resp.Diagnostics, err, "Failed to update the place "+slug, machineLoginWrite)
			return
		}
	}
	plan.apply(place)
	plan.OrgID = types.StringValue(r.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete retires the place. A place in use is refused by the service, unchanged,
// and stays in state. It is never retired by setting its status: that would end
// a place with work on it.
func (r *executionTargetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state executionTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !orgPlace(r.client, &resp.Diagnostics) ||
		!sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	slug := state.Slug.ValueString()
	// A revoked place is already out of service, and stays as a person left it.
	place, err := findPlace(ctx, r.client, slug, spaceKindOrg)
	if err != nil {
		addPlaceError(&resp.Diagnostics, false, err, "Failed to read the place "+slug)
		return
	}
	if place != nil && place.Status == placeStatusRevoked {
		return
	}
	err = r.client.RetireExecutionTarget(ctx, slug)
	if err == nil {
		return
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Code == client.CodeExecutionTargetInUse {
		resp.Diagnostics.AddError("Cannot retire the place "+slug+": it is in use", inUseDetail(apiErr))
		return
	}
	// A 404 is a retired place only when the list says so; otherwise the service
	// does not have the route, or this is not the place's organization.
	if apiErr != nil && apiErr.Status == http.StatusNotFound {
		if place, readErr := findPlace(ctx, r.client, slug, spaceKindOrg); readErr == nil &&
			place != nil && place.Status == placeStatusRevoked {
			return
		}
	}
	addPlaceActError(&resp.Diagnostics, err, "Failed to retire the place "+slug, machineLoginRetire)
}

// inUseDetail lists what still uses a place, as the service named it.
func inUseDetail(e *client.APIError) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Nothing was changed: the place keeps working and stays in state. %s", e.Error())
	for _, u := range e.InUse {
		fmt.Fprintf(&b, "\n  - %s %s", u.Kind, u.ID)
		if u.Name != "" {
			fmt.Fprintf(&b, " (%s)", u.Name)
		}
		if u.State != "" {
			fmt.Fprintf(&b, ": %s", u.State)
		}
	}
	if e.Total > len(e.InUse) {
		fmt.Fprintf(&b, "\n  and %d more", e.Total-len(e.InUse))
	}
	b.WriteString("\nEnd these first. To stop new work while they finish, set `draining = true`, apply, and destroy later.")
	return b.String()
}

// ImportState takes the slug.
func (r *executionTargetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("slug"), req, resp)
}
