// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.Resource                = (*standingGrantResource)(nil)
	_ resource.ResourceWithConfigure   = (*standingGrantResource)(nil)
	_ resource.ResourceWithImportState = (*standingGrantResource)(nil)
)

type standingGrantResource struct {
	client *client.Client
}

// NewStandingGrantResource is the factory registered with the provider.
func NewStandingGrantResource() resource.Resource {
	return &standingGrantResource{}
}

// standingGrantModel mirrors a capability grant. Reason is write-only: the API
// stores it for the audit and never returns it.
type standingGrantModel struct {
	ID                  types.String         `tfsdk:"id"`
	SubjectKind         types.String         `tfsdk:"subject_kind"`
	SubjectRef          types.String         `tfsdk:"subject_ref"`
	Capability          types.String         `tfsdk:"capability"`
	Environment         types.String         `tfsdk:"environment"`
	Reason              types.String         `tfsdk:"reason"`
	Where               jsontypes.Normalized `tfsdk:"where"`
	WhereNormalized     jsontypes.Normalized `tfsdk:"where_normalized"`
	CredentialBindingID types.String         `tfsdk:"credential_binding_id"`
}

func (r *standingGrantResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_standing_grant"
}

func (r *standingGrantResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A standing capability grant in the organisation, written without per-invocation approval " +
			"(for example a service principal's `biome:install@1`), through the authorization-api's org-admin grant " +
			"routes the xema-web role grant form uses. It needs the provider's `api_base_url`. The id is the grant id; " +
			"import an existing grant with it. A grant has no field to change: any change replaces it. Destroying the " +
			"resource revokes the grant. The API admits the write only for a person's own org-admin credential; " +
			"its refusal is shown as sent.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The grant id.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"subject_kind": schema.StringAttribute{
				Required:      true,
				Description:   "The kind of subject the grant is for, for example `service_principal` or `user`. A change replaces the grant.",
				PlanModifiers: replace,
			},
			"subject_ref": schema.StringAttribute{
				Required:      true,
				Description:   "The subject the grant is for (the service principal or user id). A change replaces the grant.",
				PlanModifiers: replace,
			},
			"capability": schema.StringAttribute{
				Required:      true,
				Description:   "The capability, for example `biome:install@1`. A change replaces the grant.",
				PlanModifiers: replace,
			},
			"environment": schema.StringAttribute{
				Required:      true,
				Description:   "The environment slug the grant applies in. A change replaces the grant.",
				PlanModifiers: replace,
			},
			"reason": schema.StringAttribute{
				Required:  true,
				WriteOnly: true,
				Description: "Why the grant is written without per-invocation approval. The API stores it on the grant " +
					"and in its audit entry, and never returns it, so it is write-only: read from the configuration on " +
					"create only, never stored in the plan or state. Changing it later changes nothing. Needs Terraform " +
					"1.11 or later.",
			},
			"where": schema.StringAttribute{
				Optional:   true,
				CustomType: jsontypes.NormalizedType{},
				Description: "A JSON object (write it with `jsonencode`) that scopes the grant over the attributes the " +
					"capability's owner declares. The API stores its admitted normal form; the provider keeps what you " +
					"declared while that form is unchanged, and shows the API's form (a diff) when it changes out of band. " +
					"A change replaces the grant.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"where_normalized": schema.StringAttribute{
				Computed:    true,
				CustomType:  jsontypes.NormalizedType{},
				Description: "The API's form of `where`, as last observed; null for an unscoped grant.",
			},
			"credential_binding_id": schema.StringAttribute{
				Optional:      true,
				Description:   "The credential binding the grant explicitly points at. A change replaces the grant.",
				PlanModifiers: replace,
			},
		},
	}
}

func (r *standingGrantResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// body is the createStanding request: the org is the caller's, never sent.
func (m standingGrantModel) body(reason string) (map[string]any, error) {
	body := map[string]any{
		"subjectKind": m.SubjectKind.ValueString(),
		"subjectRef":  m.SubjectRef.ValueString(),
		"capability":  m.Capability.ValueString(),
		"environment": m.Environment.ValueString(),
		"reason":      reason,
	}
	if known(m.Where) {
		obj, err := whereObject(m.Where)
		if err != nil {
			return nil, err
		}
		body["where"] = obj
	}
	if v := optString(m.CredentialBindingID); v != "" {
		body["credentialBindingId"] = v
	}
	return body, nil
}

// filter narrows the grant list by the identity fields state holds (never the environment, which an update can move) (none after
// an import, before the first read).
func (m standingGrantModel) filter() client.GrantFilter {
	return client.GrantFilter{
		SubjectKind: optString(m.SubjectKind), SubjectRef: optString(m.SubjectRef),
		Capability: optString(m.Capability),
	}
}

// applyReadback sets the model from the grant. `where` follows the same rule as
// xema_authorization_binding (see its applyReadback): the API stores the
// admitted form, so `where` stays as declared while the API's form is unchanged
// since last observed. Reason is never touched: the API does not return it.
func (m *standingGrantModel) applyReadback(g *client.StandingGrant) {
	m.ID = types.StringValue(g.ID)
	m.SubjectKind = types.StringValue(g.SubjectKind)
	m.SubjectRef = types.StringValue(g.SubjectRef)
	m.Capability = types.StringValue(g.Capability)
	m.Environment = types.StringValue(g.Environment)
	if g.CredentialBindingID != nil {
		m.CredentialBindingID = strOrNull(*g.CredentialBindingID)
	} else {
		m.CredentialBindingID = types.StringNull()
	}
	spec := map[string]any{}
	if len(g.Where) > 0 {
		spec["where"] = g.Where
	}
	door := liveWhere(spec)
	if !m.WhereNormalized.IsUnknown() && !sameWhere(m.WhereNormalized, door) {
		m.Where = door
	}
	m.WhereNormalized = door
}

func (r *standingGrantResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan standingGrantModel
	var reason types.String
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("reason"), &reason)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, err := plan.body(reason.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("where"), "Invalid where", err.Error())
		return
	}
	g, err := r.client.CreateStandingGrant(ctx, body)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to create standing grant")
		return
	}
	plan.applyReadback(g)
	plan.Reason = types.StringNull() // write-only: never in state
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *standingGrantResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state standingGrantModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	g, err := r.client.FindGrant(ctx, state.ID.ValueString(), state.filter())
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to read standing grant")
		return
	}
	if g == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.applyReadback(g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never planned: every attribute requires replacement.
func (r *standingGrantResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Standing grants are immutable",
		"A grant has no field to change; a different subject, capability, environment, scope or credential binding replaces the resource.")
}

// Delete revokes the grant. A 404 is done only once the list confirms the grant
// is gone: a 404 from anywhere else (a wrong route, a gateway) must not drop
// authority from state while the grant stands.
func (r *standingGrantResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state standingGrantModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	err := r.client.RevokeGrant(ctx, id)
	if err == nil {
		return
	}
	if !client.IsNotFound(err) {
		addGatewayError(&resp.Diagnostics, err, fmt.Sprintf("Failed to revoke standing grant %s", id))
		return
	}
	g, listErr := r.client.FindGrant(ctx, id, state.filter())
	if listErr != nil {
		addGatewayError(&resp.Diagnostics, listErr, fmt.Sprintf("Revoke of standing grant %s answered 404 and the list could not confirm it is gone", id))
		return
	}
	if g != nil {
		addGatewayError(&resp.Diagnostics, err, fmt.Sprintf("Failed to revoke standing grant %s (404, but it is still listed)", id))
	}
}

func (r *standingGrantResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
