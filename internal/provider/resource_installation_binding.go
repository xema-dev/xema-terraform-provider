// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.Resource                = (*installationBindingResource)(nil)
	_ resource.ResourceWithConfigure   = (*installationBindingResource)(nil)
	_ resource.ResourceWithImportState = (*installationBindingResource)(nil)
)

// The installation roles the door binds.
const (
	installationRoleOwner = "installation_owner"
	installationRoleAdmin = "installation_admin"
)

var installationBindingRoles = []string{installationRoleOwner, installationRoleAdmin}

// installationSubjectPattern is `user:<non-empty id>`, the one subject the live
// door admits today. A person who has not signed in yet is bound through the
// door's pending routes, which a later release of this resource takes as an
// optional `person` block (and `subject` then becomes optional), so no
// configuration written now changes.
var installationSubjectPattern = regexp.MustCompile(`^user:.+$`)

type installationBindingResource struct {
	client *client.Client
}

// NewInstallationBindingResource is the factory registered with the provider.
func NewInstallationBindingResource() resource.Resource {
	return &installationBindingResource{}
}

// installationBindingModel mirrors a live installation binding.
type installationBindingModel struct {
	ID        types.String `tfsdk:"id"`
	Role      types.String `tfsdk:"role"`
	Subject   types.String `tfsdk:"subject"`
	Until     types.String `tfsdk:"until"`
	BindingID types.String `tfsdk:"binding_id"`
	CreatedBy types.String `tfsdk:"created_by"`
	CreatedAt types.String `tfsdk:"created_at"`
}

// installationSubjectValidator accepts `user:<id>` with a non-empty id.
type installationSubjectValidator struct{}

func (installationSubjectValidator) Description(context.Context) string {
	return "value must be `user:<id>` with a non-empty id"
}

func (v installationSubjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (installationSubjectValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if got := req.ConfigValue.ValueString(); !installationSubjectPattern.MatchString(got) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid subject",
			fmt.Sprintf("The subject must be `user:<id>` with a non-empty id; got %q.", got))
	}
}

// rfc3339Validator refuses a string that is not an RFC 3339 timestamp.
type rfc3339Validator struct{}

func (rfc3339Validator) Description(context.Context) string {
	return "value must be an RFC 3339 timestamp"
}

func (v rfc3339Validator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (rfc3339Validator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := time.Parse(time.RFC3339, req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid timestamp",
			fmt.Sprintf("Value must be an RFC 3339 timestamp such as 2027-01-01T00:00:00Z; got %q.", req.ConfigValue.ValueString()))
	}
}

// untilReplaceIf plans a replacement only when `until` names another instant (or
// is set or unset). The same instant written another way, after an import or a
// reformat by the door, is an in-place update that never calls the door: a
// replace is unbind and bind, which the door refuses on the only durable Owner.
func untilReplaceIf() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !sameUntil(req.StateValue, req.PlanValue)
		},
		"Requires replacement when `until` is another instant.",
		"Requires replacement when `until` is another instant.",
	)
}

// sameUntil reports whether two `until` values are both unset or name the same instant.
func sameUntil(a, b types.String) bool {
	if a.IsNull() || b.IsNull() {
		return a.IsNull() && b.IsNull()
	}
	return sameInstant(a.ValueString(), b.ValueString())
}

func (r *installationBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_installation_binding"
}

func (r *installationBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Description: "An installation role binding (Installation Owner or Installation Admin) of a person, through the " +
			"authorization-api's installation-binding door. It is managed as the signed-in owner: the provider token " +
			"must be an Installation Owner's own user token (not a service principal's) from the installation's home " +
			"realm, and the door's refusal is shown as sent. It needs the provider's `api_base_url`; it sends no org " +
			"header and works with or without `org`. A bind that already stands with the same terms is adopted (the " +
			"apply warns), so apply converges; destroying the resource unbinds it. Changing `until` replaces the " +
			"binding (unbind, then bind), so changing it on the only durable Owner is refused: bind another Owner " +
			"first. Do not use `create_before_destroy` on it: the same key would conflict. The installation always " +
			"keeps at least one durable Installation Owner (an Owner without `until`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "`<role>/<subject>`, the key the binding is imported by.",
				PlanModifiers: keep,
			},
			"role": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(installationRoleOwner),
				Description: "`installation_owner` (default) or `installation_admin`. A change replaces the binding.",
				Validators:  []validator.String{stringOneOfValidator{allowed: installationBindingRoles}},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"subject": schema.StringAttribute{
				Required:      true,
				Description:   "The person bound, `user:<id>`. A change replaces the binding.",
				Validators:    []validator.String{installationSubjectValidator{}},
				PlanModifiers: replace,
			},
			"until": schema.StringAttribute{
				Optional: true,
				Description: "RFC 3339 timestamp the binding ends at; unset for no end. The door answers 409 for other " +
					"terms on a live key, so a change to another instant replaces the binding; the same instant written " +
					"another way (another offset) is no change.",
				Validators:    []validator.String{rfc3339Validator{}},
				PlanModifiers: []planmodifier.String{untilReplaceIf()},
			},
			"binding_id": schema.StringAttribute{
				Computed:      true,
				Description:   "The binding id the door minted.",
				PlanModifiers: keep,
			},
			"created_by": schema.StringAttribute{
				Computed:      true,
				Description:   "The subject that wrote the binding.",
				PlanModifiers: keep,
			},
			"created_at": schema.StringAttribute{
				Computed:      true,
				Description:   "When the binding was written (RFC 3339).",
				PlanModifiers: keep,
			},
		},
	}
}

func (r *installationBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	// The door is installation-scoped: it does not depend on the provider's org.
	r.client = clientFromProviderData(req.ProviderData, operatorScoped, &resp.Diagnostics)
}

func (m installationBindingModel) key() client.InstallationBindingKey {
	return client.InstallationBindingKey{Role: m.Role.ValueString(), Subject: m.Subject.ValueString()}
}

func installationBindingID(role, subject string) string {
	return role + "/" + subject
}

// applyReadback sets the model from the live binding. The declared `until` is
// kept while the door's value is the same instant, so its formatting is no diff.
func (m *installationBindingModel) applyReadback(b *client.InstallationBinding) {
	m.ID = types.StringValue(installationBindingID(b.Role, b.Subject))
	m.Role = types.StringValue(b.Role)
	m.Subject = types.StringValue(b.Subject)
	m.BindingID = types.StringValue(b.ID)
	m.CreatedBy = types.StringValue(b.CreatedBy)
	m.CreatedAt = types.StringValue(b.CreatedAt)
	switch {
	case b.Until == nil:
		m.Until = types.StringNull()
	case known(m.Until) && sameInstant(m.Until.ValueString(), *b.Until):
		// keep the declared form
	default:
		m.Until = types.StringValue(*b.Until)
	}
}

func (r *installationBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan installationBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	b, written, err := r.client.BindInstallation(ctx, plan.key(), optString(plan.Until))
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to bind installation role")
		return
	}
	if !written {
		resp.Diagnostics.AddWarning("Installation binding already stood",
			fmt.Sprintf("The binding %s already stood with the same terms and is now managed by this resource: "+
				"destroying the resource unbinds it.", installationBindingID(b.Role, b.Subject)))
	}
	plan.applyReadback(b)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *installationBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state installationBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := r.client.ListInstallationBindings(ctx)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to read installation bindings")
		return
	}
	key := state.key()
	for i := range list.Bindings {
		if b := &list.Bindings[i]; b.Role == key.Role && b.Subject == key.Subject {
			state.applyReadback(b)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

// Update is never planned: every user attribute requires replacement. It copies
// the plan to state, as the other all-replace resources do.
func (r *installationBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan installationBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete unbinds. Nothing live (ended false) is done. The door refuses the last
// durable Installation Owner; that refusal is reported and the resource stays in
// state.
func (r *installationBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state installationBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := installationBindingID(state.Role.ValueString(), state.Subject.ValueString())
	if _, _, err := r.client.UnbindInstallation(ctx, state.key()); err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.Code == client.CodeInstallationLastOwner {
			resp.Diagnostics.AddError(fmt.Sprintf("Cannot unbind %s: it is the last durable Installation Owner", id),
				"The installation keeps at least one durable Installation Owner: add another xema_installation_binding "+
					"with role installation_owner (no until), apply, then remove this one. "+
					fmt.Sprintf("The API refused the request: %s", apiErr.Error()))
			return
		}
		addGatewayError(&resp.Diagnostics, err, fmt.Sprintf("Failed to unbind %s", id))
	}
}

// ImportState takes `<role>/<subject>`, split on the first `/`.
func (r *installationBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	role, subject, ok := strings.Cut(req.ID, "/")
	valid := false
	for _, allowed := range installationBindingRoles {
		valid = valid || allowed == role
	}
	if !ok || !valid || !installationSubjectPattern.MatchString(subject) {
		resp.Diagnostics.AddError("Invalid import id",
			fmt.Sprintf("The import id must be `<role>/<subject>` with role %s and subject `user:<id>`; got %q.",
				strings.Join(installationBindingRoles, " or "), req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), installationBindingID(role, subject))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("role"), role)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("subject"), subject)...)
}
