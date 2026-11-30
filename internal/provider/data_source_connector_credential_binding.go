// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ datasource.DataSource              = (*connectorCredentialBindingDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*connectorCredentialBindingDataSource)(nil)
)

type connectorCredentialBindingDataSource struct {
	client *client.Client
}

// NewConnectorCredentialBindingDataSource is the factory registered with the provider.
func NewConnectorCredentialBindingDataSource() datasource.DataSource {
	return &connectorCredentialBindingDataSource{}
}

// connectorCredentialBindingDataModel is the non-secret view of a connector
// credential binding: it has no secret_fields and no secret_version.
type connectorCredentialBindingDataModel struct {
	ID                  types.String `tfsdk:"id"`
	ScopeTier           types.String `tfsdk:"scope_tier"`
	Connector           types.String `tfsdk:"connector"`
	CredentialKind      types.String `tfsdk:"credential_kind"`
	CredentialFields    types.Map    `tfsdk:"credential_fields"`
	AllowedCapabilities types.List   `tfsdk:"allowed_capabilities"`
	AllowedActions      types.List   `tfsdk:"allowed_actions"`
	AllowedResources    types.List   `tfsdk:"allowed_resources"`
	Version             types.Int64  `tfsdk:"version"`
}

func (d *connectorCredentialBindingDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_connector_credential_binding"
}

func (d *connectorCredentialBindingDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	list := func(desc string) schema.ListAttribute {
		return schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: desc}
	}
	resp.Schema = schema.Schema{
		Description: "Look up a live connector credential binding by the broker's binding id. Only the " +
			"non-secret fields are returned; the secret is never returned. Reading a revoked binding is refused.",
		Attributes: map[string]schema.Attribute{
			"id":                   schema.StringAttribute{Required: true, Description: "The credential broker's binding id."},
			"scope_tier":           schema.StringAttribute{Computed: true, Description: "The scope tier; `org`."},
			"connector":            schema.StringAttribute{Computed: true, Description: "The connector slug."},
			"credential_kind":      schema.StringAttribute{Computed: true, Description: "The credential kind the connector declares."},
			"credential_fields":    schema.MapAttribute{Computed: true, ElementType: types.StringType, Description: "The non-secret fields of the credential kind."},
			"allowed_capabilities": list("Capabilities the binding may be used for."),
			"allowed_actions":      list("Actions the binding may be used for."),
			"allowed_resources":    list("Resources the binding may be used on."),
			"version":              schema.Int64Attribute{Computed: true, Description: "The binding's version."},
		},
	}
}

func (d *connectorCredentialBindingDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (d *connectorCredentialBindingDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data connectorCredentialBindingDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	res, err := d.client.Read(ctx, credentialBindingKind, data.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to read connector credential binding", err.Error())
		return
	}
	// A revoked binding is refused: it is never handed out as a live credential.
	if connectorBindingRevoked(res) {
		resp.Diagnostics.AddError("Connector credential binding is revoked",
			"Binding "+data.ID.ValueString()+" is revoked and cannot be used.")
		return
	}
	// Reuse the resource's readback on a model that carries no secret: the
	// secret fields are dropped, never copied to the data source state.
	m := connectorCredentialBindingModel{CredentialFields: types.MapNull(types.StringType)}
	m.applyReadback(res)
	data = connectorCredentialBindingDataModel{
		ID:                  m.ID,
		ScopeTier:           m.ScopeTier,
		Connector:           m.Connector,
		CredentialKind:      m.CredentialKind,
		CredentialFields:    m.CredentialFields,
		AllowedCapabilities: m.AllowedCapabilities,
		AllowedActions:      m.AllowedActions,
		AllowedResources:    m.AllowedResources,
		Version:             m.Version,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
