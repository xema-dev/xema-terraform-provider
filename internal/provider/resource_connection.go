// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// connectionKind is the XemaResourceKind wire value of a connection.
const connectionKind = "connection"

// The scope_tier values whose connections not every caller may read.
const (
	connectionTierUser    = "user"
	connectionTierProject = "project"
)

var (
	_ resource.Resource                = (*connectionResource)(nil)
	_ resource.ResourceWithConfigure   = (*connectionResource)(nil)
	_ resource.ResourceWithImportState = (*connectionResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*connectionResource)(nil)
)

type connectionResource struct {
	client *client.Client
}

// NewConnectionResource is the factory registered with the provider.
func NewConnectionResource() resource.Resource {
	return &connectionResource{}
}

// connectionModel mirrors the connection kind. The credential is an existing
// credential binding named by id; no secret is ever part of the model.
type connectionModel struct {
	ID                   types.String `tfsdk:"id"`
	Provider             types.String `tfsdk:"provider_slug"`
	Name                 types.String `tfsdk:"name"`
	ScopeTier            types.String `tfsdk:"scope_tier"`
	CredentialKind       types.String `tfsdk:"credential_kind"`
	Endpoint             types.String `tfsdk:"endpoint"`
	CredentialBindingID  types.String `tfsdk:"credential_binding_id"`
	EndpointRevision     types.Int64  `tfsdk:"endpoint_revision"`
	CredentialsSuspended types.Bool   `tfsdk:"credentials_suspended"`
}

func (r *connectionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_connection"
}

func (r *connectionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A connection to an external provider in the connector gateway, authenticated by an " +
			"existing credential binding named by id (`credential_binding_id`, for example from " +
			"`xema_credential_binding`); the configuration never carries a secret. The provider, name, " +
			"scope tier and credential kind cannot change: a change replaces the connection. The endpoint " +
			"and the credential binding update in place; a changed endpoint suspends the connection's " +
			"credentials, so the binding is re-bound after every endpoint change. The gateway has no " +
			"endpoint clear: once set, an endpoint can only change to another value. Destroying the " +
			"resource deletes the connection (the bound credential binding stays with its owner). Import an " +
			"existing connection by its id; adopting an existing managedKey connection is unsupported, " +
			"because the connection list route refuses managedKey connections.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The connector gateway's connection id.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"provider_slug": schema.StringAttribute{
				Required:      true,
				Description:   "The external provider the connection is to. A change replaces the connection.",
				PlanModifiers: replace,
			},
			"name": schema.StringAttribute{
				Required:      true,
				Description:   "The connection's name. A change replaces the connection.",
				PlanModifiers: replace,
			},
			"scope_tier": schema.StringAttribute{
				Required: true,
				Description: "The owner tier: `org`, `user` or `project`. Only an `org` connection can be created; a `user` or " +
					"`project` one comes into the state only by `terraform import`, and a change that would replace it " +
					"is refused at plan time. A change replaces an `org` connection. " +
					"Not every caller can see a `user` or a `project` connection: when one is answered as not found, a refresh keeps it in the " +
					"state with a warning and a destroy fails, because it may still exist.",
				PlanModifiers: replace,
			},
			"credential_kind": schema.StringAttribute{
				Required: true,
				Description: "The credential kind the connection declares; the bound credential binding must be " +
					"of this kind. A change replaces the connection.",
				PlanModifiers: replace,
			},
			"endpoint": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "The connection's endpoint. Updates in place and re-binds the credential. The " +
					"gateway cannot clear an endpoint, so removing it from the configuration keeps the live one.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"credential_binding_id": schema.StringAttribute{
				Required: true,
				Description: "The id of an existing credential binding (for example " +
					"`xema_credential_binding.example.id`). Updates in place. Reads as drift while the " +
					"connection's credential is absent or suspended.",
			},
			"endpoint_revision": schema.Int64Attribute{
				Computed:    true,
				Description: "Read-only: the endpoint's revision, advanced by each endpoint change. The server reads and sends it; it is not configurable.",
			},
			"credentials_suspended": schema.BoolAttribute{
				Computed:    true,
				Description: "Read-only: whether the connection's credentials are suspended (an endpoint or settings change).",
			},
		},
	}
}

func (r *connectionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// goneOn404 reports whether a 404 for this connection means it no longer exists.
// A person's own or a project's connection answers 404 to a caller who may not
// read it too, so for those tiers a 404 proves nothing.
func (m connectionModel) goneOn404() bool {
	switch m.ScopeTier.ValueString() {
	case connectionTierUser, connectionTierProject:
		return false
	}
	return true
}

// notVisible explains a 404 that does not prove the connection is gone.
func (m connectionModel) notVisible() string {
	id := m.ID.ValueString()
	whose, reader, deleter := "a person's own", "Only its owner can see it", "Its owner can delete it with their own login"
	if m.ScopeTier.ValueString() == connectionTierProject {
		whose, reader, deleter = "a project's", "A caller who may not read it gets the same answer", "An administrator who may delete it can do so"
	}
	return "Connection " + id + " is " + whose + " (scope_tier = \"" + m.ScopeTier.ValueString() + "\") and was answered as not found. " +
		reader + ", so it may still exist and be hidden from this caller. It is kept in the state. " +
		deleter + " (DELETE /org-connections/" + id + " on the connector gateway); " +
		"once it is gone, remove it from the state with `terraform state rm`."
}

func (m connectionModel) toSpec() map[string]any {
	spec := map[string]any{
		"provider":            m.Provider.ValueString(),
		"name":                m.Name.ValueString(),
		"scopeTier":           m.ScopeTier.ValueString(),
		"credentialKind":      m.CredentialKind.ValueString(),
		"credentialBindingId": m.CredentialBindingID.ValueString(),
	}
	if v := optString(m.Endpoint); v != "" {
		spec["endpoint"] = v
	}
	return spec
}

func (m *connectionModel) applyReadback(res *client.Resource) {
	m.ID = types.StringValue(res.PhysicalID)
	m.Provider = types.StringValue(specString(res.Spec, "provider"))
	m.Name = types.StringValue(specString(res.Spec, "name"))
	m.ScopeTier = types.StringValue(specString(res.Spec, "scopeTier"))
	m.CredentialKind = types.StringValue(specString(res.Spec, "credentialKind"))
	m.Endpoint = strOrNull(specString(res.Spec, "endpoint"))
	// Null while the credential is absent or suspended: it plans as drift.
	m.CredentialBindingID = strOrNull(specString(res.Spec, "credentialBindingId"))
	if v, ok := res.Status["endpointRevision"].(float64); ok {
		m.EndpointRevision = types.Int64Value(int64(v))
	} else {
		m.EndpointRevision = types.Int64Null()
	}
	if v, ok := res.Status["credentialsSuspended"].(bool); ok {
		m.CredentialsSuspended = types.BoolValue(v)
	} else {
		m.CredentialsSuspended = types.BoolValue(false)
	}
}

func (r *connectionResource) finish(ctx context.Context, plan *connectionModel, id string, diags *diag.Diagnostics, set func(*connectionModel) diag.Diagnostics) {
	res, err := r.client.Read(ctx, connectionKind, id)
	if err != nil {
		diags.AddError("Failed to read connection after write", err.Error())
		return
	}
	plan.applyReadback(res)
	diags.Append(set(plan)...)
}

func (r *connectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan connectionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	handle, err := r.client.Create(ctx, connectionKind, plan.toSpec())
	if err != nil {
		resp.Diagnostics.AddError("Failed to create connection", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, handle.Refusal)
	saveCreated(ctx, req.Plan, &resp.State, handle.PhysicalID, &resp.Diagnostics)
	r.finish(ctx, &plan, handle.PhysicalID, &resp.Diagnostics, func(m *connectionModel) diag.Diagnostics {
		return resp.State.Set(ctx, m)
	})
}

func (r *connectionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state connectionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	res, err := r.client.Read(ctx, connectionKind, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			if state.goneOn404() {
				resp.State.RemoveResource(ctx)
			} else {
				resp.Diagnostics.AddWarning("Connection not visible", state.notVisible())
			}
			return
		}
		resp.Diagnostics.AddError("Failed to read connection", err.Error())
		return
	}
	state.applyReadback(res)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *connectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state connectionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	updated, err := r.client.Update(ctx, connectionKind, id, plan.toSpec())
	if err != nil {
		resp.Diagnostics.AddError("Failed to update connection", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, updated.Refusal)
	plan.ID = state.ID
	r.finish(ctx, &plan, id, &resp.Diagnostics, func(m *connectionModel) diag.Diagnostics {
		return resp.State.Set(ctx, m)
	})
}

// ModifyPlan refuses, before anything is deleted, what needs a user or project
// connection to be created: the control plane creates org connections only, so
// those come by import and a replacement would delete one and then be refused.
func (r *connectionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan connectionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() {
		if tier := plan.ScopeTier.ValueString(); tier == connectionTierUser || tier == connectionTierProject {
			resp.Diagnostics.AddAttributeError(path.Root("scope_tier"), "Only an org connection can be created",
				"A connection with scope_tier = \""+tier+"\" cannot be created or recreated here. Create it on the "+
					"connector gateway and bring it in with `terraform import`.")
		}
		return
	}
	var state connectionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || state.goneOn404() {
		return
	}
	if !plan.Provider.Equal(state.Provider) || !plan.Name.Equal(state.Name) ||
		!plan.ScopeTier.Equal(state.ScopeTier) || !plan.CredentialKind.Equal(state.CredentialKind) {
		resp.Diagnostics.AddError("Imported connection cannot be replaced",
			"Connection "+state.ID.ValueString()+" (scope_tier = \""+state.ScopeTier.ValueString()+"\") cannot be recreated: "+
				"the control plane creates org connections only, so a replacement would delete it and then fail. Keep "+
				"provider_slug, name, scope_tier and credential_kind as imported, or stop managing it with "+
				"`terraform state rm`: a new user or project connection is then made on the connector gateway and "+
				"brought in with `terraform import`, and an org one can be declared as another resource.")
	}
}

// Delete removes the connection. A 404 is success only where it proves the
// connection is gone; for a person's own or a project's connection it is an
// error, which keeps the state.
func (r *connectionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state connectionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Delete(ctx, connectionKind, state.ID.ValueString())
	switch {
	case err == nil:
	case !client.IsNotFound(err):
		resp.Diagnostics.AddError("Failed to delete connection", err.Error())
	case !state.goneOn404():
		resp.Diagnostics.AddError("Connection may not be deleted", state.notVisible())
	}
}

// ImportState imports by id only: the list route refuses managedKey connections.
func (r *connectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
