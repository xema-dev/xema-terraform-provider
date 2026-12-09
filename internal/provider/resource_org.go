// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// orgKind is the XemaResourceKind wire value for organizations.
const orgKind = "org"

// ownerUnconfirmedKey is the private-state key set when a create's answer did
// not confirm the declared owner; Read repeats the warning while it is set.
const ownerUnconfirmedKey = "owner_unconfirmed"

var (
	_ resource.Resource                = (*orgResource)(nil)
	_ resource.ResourceWithConfigure   = (*orgResource)(nil)
	_ resource.ResourceWithImportState = (*orgResource)(nil)
)

type orgResource struct {
	client *client.Client
}

// NewOrgResource is the factory registered with the provider.
func NewOrgResource() resource.Resource {
	return &orgResource{}
}

// orgModel mirrors the org kind spec. `name` is the immutable realm-unique slug.
type orgModel struct {
	ID          types.String         `tfsdk:"id"`
	Name        types.String         `tfsdk:"name"`
	DisplayName types.String         `tfsdk:"display_name"`
	Domain      types.String         `tfsdk:"domain"`
	Metadata    jsontypes.Normalized `tfsdk:"metadata"`
}

// orgResourceModel is the resource's model: the org kind spec plus the
// create-only `owner`. The data source keeps using orgModel, which has no owner.
type orgResourceModel struct {
	ID          types.String         `tfsdk:"id"`
	Name        types.String         `tfsdk:"name"`
	DisplayName types.String         `tfsdk:"display_name"`
	Domain      types.String         `tfsdk:"domain"`
	Metadata    jsontypes.Normalized `tfsdk:"metadata"`
	Owner       *orgOwnerModel       `tfsdk:"owner"`
}

// orgOwnerModel is the org's first owner, a person named by email.
type orgOwnerModel struct {
	Email types.String `tfsdk:"email"`
}

// ownerEmailValidator refuses a value that cannot be an email address: empty,
// with whitespace or control characters, or without a local part, an "@" and a
// domain. The service stays the authority and judges the address again.
type ownerEmailValidator struct{}

func (ownerEmailValidator) Description(context.Context) string {
	return "must be an email address: a local part, \"@\" and a domain, with no whitespace"
}

func (v ownerEmailValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (ownerEmailValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	at := strings.LastIndex(value, "@")
	if at < 1 || at == len(value)-1 || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		// The value is not echoed: it is a person's address.
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid owner email",
			fmt.Sprintf("%s must be an email address: a local part, \"@\" and a domain, with no whitespace.", req.Path))
	}
}

func (r *orgResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org"
}

func (r *orgResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Xema organization (tenant), managed through identity-api via the control plane. " +
			"Creating, updating and deleting an org is an installation operation: it uses the control-plane " +
			"installation surface and needs a platform-admin token; the configured `org` is only the request's " +
			"transport context. Installation authority does not imply org admin, and vice versa. An org admin reads their own org with the " +
			"`xema_org` data source.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Organization id (the control-plane physical id / identity org id).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Organization slug (realm-unique, lowercase). Immutable natural key.",
			},
			"display_name": schema.StringAttribute{
				Required:    true,
				Description: "Human-readable organization name.",
			},
			"domain": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional org domain (unique within the realm).",
			},
			"metadata": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				CustomType:  jsontypes.NormalizedType{},
				Description: "Optional free-form metadata as a JSON object.",
			},
			"owner": schema.SingleNestedAttribute{
				Optional: true,
				Description: "The org's first owner, a person named by email, applied only at creation: an existing verified " +
					"account becomes the owner (member); a new address receives an owner invitation and a set-password mail " +
					"(invited). A platform_owner claim never confers org membership. It is create-only: changing or " +
					"removing it after creation does not replace the org and is never sent (a warning is shown); manage " +
					"members through the org's membership. It is not read back, and an imported org has it null. Absent: " +
					"the org is created without an owner.",
				Attributes: map[string]schema.Attribute{
					"email": schema.StringAttribute{
						Required:    true,
						Sensitive:   true,
						Description: "Email address of the first owner.",
						Validators:  []validator.String{ownerEmailValidator{}},
					},
				},
			},
		},
	}
}

func (r *orgResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, operatorScoped, &resp.Diagnostics)
}

// toSpec is the spec of an update: it never carries `owner`, which the
// control plane refuses on update (400 ORG_OWNER_CREATE_ONLY).
func (m orgResourceModel) toSpec() (map[string]any, error) {
	spec := map[string]any{
		"name":        m.Name.ValueString(),
		"displayName": m.DisplayName.ValueString(),
	}
	if d := optString(m.Domain); d != "" {
		spec["domain"] = d
	}
	meta, err := normalizedToValue(m.Metadata)
	if err != nil {
		return nil, err
	}
	if meta != nil {
		spec["metadata"] = meta
	}
	return spec, nil
}

// toCreateSpec is toSpec plus the optional first owner, sent only at creation.
func (m orgResourceModel) toCreateSpec() (map[string]any, error) {
	spec, err := m.toSpec()
	if err != nil {
		return nil, err
	}
	if m.Owner != nil && !m.Owner.Email.IsNull() && !m.Owner.Email.IsUnknown() {
		spec["owner"] = map[string]any{"email": m.Owner.Email.ValueString()}
	}
	return spec, nil
}

// applyReadback sets the spec fields; `owner` is not read back and keeps its value.
func (m *orgResourceModel) applyReadback(spec map[string]any) {
	m.Name = types.StringValue(specString(spec, "name"))
	m.DisplayName = types.StringValue(specString(spec, "displayName"))
	m.Domain = strOrNull(specString(spec, "domain"))
	m.Metadata = specNormalized(spec, "metadata")
}

func (m *orgModel) applyReadback(spec map[string]any) {
	m.Name = types.StringValue(specString(spec, "name"))
	m.DisplayName = types.StringValue(specString(spec, "displayName"))
	m.Domain = strOrNull(specString(spec, "domain"))
	m.Metadata = specNormalized(spec, "metadata")
}

// ownerOutcomeWarning explains an owner invitation whose mail was not sent. It
// names the delivery outcome and reason, never the address.
func ownerOutcomeWarning(owner *client.OrgOwnerOutcome) (string, string, bool) {
	if owner == nil || owner.Outcome != "invited" {
		return "", "", false
	}
	if owner.Delivery != nil && owner.Delivery.Outcome == "SENT" {
		return "", "", false
	}
	delivery := "none reported"
	if owner.Delivery != nil {
		delivery = owner.Delivery.Outcome
		if owner.Delivery.Reason != "" {
			delivery += " (" + owner.Delivery.Reason + ")"
		}
	}
	return "Owner invitation was not delivered",
		"The owner was invited, but the invitation mail delivery outcome is " + delivery +
			". The invitee needs the invitation re-delivered by an org administrator.", true
}

func (r *orgResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan orgResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	spec, err := plan.toCreateSpec()
	if err != nil {
		resp.Diagnostics.AddError("Invalid metadata", err.Error())
		return
	}
	handle, err := r.client.CreateInstallationOrg(ctx, spec)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create organization", err.Error())
		return
	}
	plan.ID = types.StringValue(handle.PhysicalID)
	if summary, detail, warn := ownerOutcomeWarning(handle.Owner); warn {
		resp.Diagnostics.AddWarning(summary, detail)
	}
	if plan.Owner != nil && handle.Owner == nil {
		// An older control-plane or identity-api dropped the owner. The org exists, so
		// this is a warning, not an error. State keeps the planned owner (a value
		// differing from the plan would be an inconsistent result); a private-state
		// key makes every later refresh repeat the warning.
		resp.Diagnostics.AddWarning("Owner was not confirmed",
			"the org was created but the server did not confirm the declared owner; it was not applied "+
				"(the control-plane and identity-api must accept `owner`); no member was added")
		if resp.Private != nil { // nil only outside the framework (unit tests)
			resp.Diagnostics.Append(resp.Private.SetKey(ctx, ownerUnconfirmedKey, []byte("true"))...)
		}
	}

	res, err := r.client.ReadInstallationOrg(ctx, handle.PhysicalID)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read organization after create", err.Error())
		return
	}
	plan.applyReadback(res.Spec)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *orgResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state orgResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.ReadInstallationOrg(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read organization", err.Error())
		return
	}
	state.applyReadback(res.Spec)
	// resp.Private is pre-populated from req.Private, so the key persists.
	if flag, diags := req.Private.GetKey(ctx, ownerUnconfirmedKey); !diags.HasError() && len(flag) > 0 {
		resp.Diagnostics.AddWarning("Owner was never confirmed",
			"the org's declared owner was never confirmed by the server and was not applied; "+
				"add a member through the org's membership")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *orgResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state orgResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !sameOrgOwner(plan.Owner, state.Owner) {
		resp.Diagnostics.AddWarning("Owner applies only at creation",
			"owner applies only at creation; manage members through the org's membership. The change is not sent; "+
				"the configured value is recorded so the plan converges.")
	}

	spec, err := plan.toSpec()
	if err != nil {
		resp.Diagnostics.AddError("Invalid metadata", err.Error())
		return
	}
	res, err := r.client.UpdateInstallationOrg(ctx, plan.ID.ValueString(), spec)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update organization", err.Error())
		return
	}
	plan.applyReadback(res.Spec)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// sameOrgOwner reports whether two owner values name the same email (or are both absent).
func sameOrgOwner(a, b *orgOwnerModel) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Email.Equal(b.Email)
}

func (r *orgResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state orgResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteInstallationOrg(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete organization", err.Error())
	}
}

func (r *orgResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
