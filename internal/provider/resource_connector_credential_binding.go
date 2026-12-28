// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// connectorBindingKind is the spec bindingKind of a connector credential binding.
const connectorBindingKind = "connection"

var (
	_ resource.Resource                   = (*connectorCredentialBindingResource)(nil)
	_ resource.ResourceWithConfigure      = (*connectorCredentialBindingResource)(nil)
	_ resource.ResourceWithImportState    = (*connectorCredentialBindingResource)(nil)
	_ resource.ResourceWithValidateConfig = (*connectorCredentialBindingResource)(nil)
)

type connectorCredentialBindingResource struct {
	client *client.Client
}

// NewConnectorCredentialBindingResource is the factory registered with the provider.
func NewConnectorCredentialBindingResource() resource.Resource {
	return &connectorCredentialBindingResource{}
}

// connectorCredentialBindingModel mirrors a `connection`-kind credential binding.
// secret_fields is write-only: read from the config on create and update, null in
// plan and state.
type connectorCredentialBindingModel struct {
	ID                  types.String `tfsdk:"id"`
	ScopeTier           types.String `tfsdk:"scope_tier"`
	Connector           types.String `tfsdk:"connector"`
	CredentialKind      types.String `tfsdk:"credential_kind"`
	CredentialFields    types.Map    `tfsdk:"credential_fields"`
	SecretFields        types.Map    `tfsdk:"secret_fields"`
	SecretVersion       types.String `tfsdk:"secret_version"`
	AllowedCapabilities types.List   `tfsdk:"allowed_capabilities"`
	AllowedActions      types.List   `tfsdk:"allowed_actions"`
	AllowedResources    types.List   `tfsdk:"allowed_resources"`
	Version             types.Int64  `tfsdk:"version"`
}

func (r *connectorCredentialBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_connector_credential_binding"
}

func optionalStringList(description string) schema.ListAttribute {
	return schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: description}
}

func (r *connectorCredentialBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "An organisation-tier credential binding for a connector: the sealed credential a " +
			"`xema_connection` uses to reach the connector's service. The connector's declared credential " +
			"schema decides the accepted `credential_kind` and field keys; the provider hard-codes none, and " +
			"the server's 422 names the declared ones. The id is the broker's binding id; import an existing " +
			"binding with it. The scope tier, connector and credential kind cannot change: a change replaces " +
			"the binding. `credential_fields` and the allow-lists update in place. Changing `secret_version` " +
			"rotates the secret in place with the same id, so a `xema_connection` keeps its " +
			"`credential_binding_id`. Destroying the resource revokes the binding.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The credential broker's binding id.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"scope_tier": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString("org"),
				Description:   "The scope tier; `org` (the default). A change replaces the binding.",
				PlanModifiers: replace,
			},
			"connector": schema.StringAttribute{
				Required:      true,
				Description:   "The connector slug, for example `example-erp`. A change replaces the binding.",
				PlanModifiers: replace,
			},
			"credential_kind": schema.StringAttribute{
				Required: true,
				Description: "The credential kind the connector declares, for example `basic`. The server refuses " +
					"an undeclared kind. A change replaces the binding.",
				PlanModifiers: replace,
			},
			"credential_fields": schema.MapAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "The non-secret fields of the credential kind, for example `username`. Updates in place.",
			},
			"secret_fields": schema.MapAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Sensitive:   true,
				WriteOnly:   true,
				Description: "The secret fields of the credential kind, for example `password`. Sensitive and " +
					"write-only: read from the configuration only, never stored in the plan or state, and the " +
					"service never returns them. Sent on create and when `secret_version` changes. Changing " +
					"this value alone never rotates the secret; change `secret_version` too. Needs Terraform " +
					"1.11 or later.",
			},
			"secret_version": schema.StringAttribute{
				Optional: true,
				Description: "A label you choose for the secret; required with `secret_fields`. Change it, together " +
					"with `secret_fields`, to rotate the secret in place. While it is unchanged, `secret_fields` " +
					"is never sent, so an ordinary re-apply does not rotate.",
			},
			"allowed_capabilities": optionalStringList("Capabilities the binding may be used for."),
			"allowed_actions":      optionalStringList("Actions the binding may be used for."),
			"allowed_resources":    optionalStringList("Resources the binding may be used on."),
			"version": schema.Int64Attribute{
				Computed:    true,
				Description: "Read-only: the binding's version, advanced by each in-place change or rotation.",
			},
		},
	}
}

func (r *connectorCredentialBindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var fields types.Map
	var version types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secret_fields"), &fields)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secret_version"), &version)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !fields.IsNull() && version.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("secret_version"),
			"secret_version is required with secret_fields",
			"Set `secret_version` to a label for the secret; change it to rotate the secret in place.")
	}
}

func (r *connectorCredentialBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// stringMapToSpec returns the strings of an optional map, or nil when it is
// null or unknown so the field is omitted from the document.
func stringMapToSpec(m types.Map) map[string]any {
	if m.IsNull() || m.IsUnknown() {
		return nil
	}
	out := make(map[string]any, len(m.Elements()))
	for k, e := range m.Elements() {
		if s, ok := e.(types.String); ok {
			out[k] = s.ValueString()
		}
	}
	return out
}

// toSpec builds the spec. secretFields is included only when withSecret is set.
func (m connectorCredentialBindingModel) toSpec(withSecret bool) map[string]any {
	spec := map[string]any{
		"bindingKind":    connectorBindingKind,
		"scopeTier":      m.ScopeTier.ValueString(),
		"connector":      m.Connector.ValueString(),
		"credentialKind": m.CredentialKind.ValueString(),
	}
	if f := stringMapToSpec(m.CredentialFields); f != nil {
		spec["credentialFields"] = f
	}
	for key, l := range map[string]types.List{
		"allowedCapabilities": m.AllowedCapabilities,
		"allowedActions":      m.AllowedActions,
		"allowedResources":    m.AllowedResources,
	} {
		if v := stringListToSpec(l); v != nil {
			spec[key] = v
		}
	}
	if withSecret {
		if f := stringMapToSpec(m.SecretFields); len(f) > 0 {
			spec["secretFields"] = f
		}
	}
	return spec
}

// applyReadback refreshes the server-owned fields. The server never returns a
// secret, so secret_fields and secret_version are never touched here.
func (m *connectorCredentialBindingModel) applyReadback(res *client.Resource) {
	m.ID = types.StringValue(res.PhysicalID)
	m.ScopeTier = types.StringValue(specString(res.Spec, "scopeTier"))
	m.Connector = types.StringValue(specString(res.Spec, "connector"))
	m.CredentialKind = types.StringValue(specString(res.Spec, "credentialKind"))
	if raw, ok := res.Spec["credentialFields"].(map[string]any); ok && len(raw) > 0 {
		elems := make(map[string]attr.Value, len(raw))
		for k, v := range raw {
			s, _ := v.(string)
			elems[k] = types.StringValue(s)
		}
		m.CredentialFields = types.MapValueMust(types.StringType, elems)
	} else if m.CredentialFields.IsNull() || len(m.CredentialFields.Elements()) != 0 {
		// absent on the server: null, unless declared empty (kept, so there is no spurious diff)
		m.CredentialFields = types.MapNull(types.StringType)
	}
	m.AllowedCapabilities = specToStringList(res.Spec, "allowedCapabilities")
	m.AllowedActions = specToStringList(res.Spec, "allowedActions")
	m.AllowedResources = specToStringList(res.Spec, "allowedResources")
	if v, ok := res.Status["version"].(float64); ok {
		m.Version = types.Int64Value(int64(v))
	} else {
		m.Version = types.Int64Null()
	}
}

// connectorBindingRevoked reports a binding the broker still returns but has revoked.
func connectorBindingRevoked(res *client.Resource) bool {
	return strings.EqualFold(specString(res.Status, "state"), "revoked")
}

func (r *connectorCredentialBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan connectorCredentialBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secret_fields"), &plan.SecretFields)...)
	if resp.Diagnostics.HasError() {
		return
	}
	handle, err := r.client.Create(ctx, credentialBindingKind, plan.toSpec(true))
	if err != nil {
		resp.Diagnostics.AddError("Failed to create connector credential binding", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, handle.Refusal)
	saveCreated(ctx, req.Plan, &resp.State, handle.PhysicalID, &resp.Diagnostics)
	r.finish(ctx, &plan, handle.PhysicalID, &resp.Diagnostics, func(m *connectorCredentialBindingModel) diag.Diagnostics {
		return resp.State.Set(ctx, m)
	})
}

// finish reads the binding back and stores it, keeping the config-only fields from plan.
func (r *connectorCredentialBindingResource) finish(ctx context.Context, plan *connectorCredentialBindingModel, id string, diags *diag.Diagnostics, set func(*connectorCredentialBindingModel) diag.Diagnostics) {
	res, err := r.client.Read(ctx, credentialBindingKind, id)
	if err != nil {
		diags.AddError("Failed to read connector credential binding after write", err.Error())
		return
	}
	plan.applyReadback(res)
	plan.SecretFields = types.MapNull(types.StringType) // write-only: never in state
	diags.Append(set(plan)...)
}

func (r *connectorCredentialBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state connectorCredentialBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	res, err := r.client.Read(ctx, credentialBindingKind, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read connector credential binding", err.Error())
		return
	}
	if connectorBindingRevoked(res) {
		resp.State.RemoveResource(ctx)
		return
	}
	state.applyReadback(res)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *connectorCredentialBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state connectorCredentialBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secret_fields"), &plan.SecretFields)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The secret travels only when the version moved: a re-apply never rotates.
	rotate := !plan.SecretVersion.IsNull() && !plan.SecretVersion.Equal(state.SecretVersion)
	// A moved version with no secret would record a rotation that never happened.
	if rotate && len(stringMapToSpec(plan.SecretFields)) == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("secret_fields"),
			"secret_fields is required to rotate",
			"`secret_version` changed but `secret_fields` is empty, so nothing would be rotated. "+
				"Set `secret_fields` to the new secret, or keep `secret_version` unchanged.")
		return
	}
	id := state.ID.ValueString()
	updated, err := r.client.Update(ctx, credentialBindingKind, id, plan.toSpec(rotate))
	if err != nil {
		resp.Diagnostics.AddError("Failed to update connector credential binding", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, updated.Refusal)
	plan.ID = state.ID
	r.finish(ctx, &plan, id, &resp.Diagnostics, func(m *connectorCredentialBindingModel) diag.Diagnostics {
		return resp.State.Set(ctx, m)
	})
}

// Delete revokes the binding. Already revoked or gone (404) is success.
func (r *connectorCredentialBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state connectorCredentialBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete(ctx, credentialBindingKind, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to revoke connector credential binding", err.Error())
	}
}

func (r *connectorCredentialBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
