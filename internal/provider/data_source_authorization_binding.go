// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ datasource.DataSource              = (*authorizationBindingDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*authorizationBindingDataSource)(nil)
)

type authorizationBindingDataSource struct {
	client *client.Client
}

// NewAuthorizationBindingDataSource is the factory registered with the provider.
func NewAuthorizationBindingDataSource() datasource.DataSource {
	return &authorizationBindingDataSource{}
}

func (d *authorizationBindingDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_authorization_binding"
}

func (d *authorizationBindingDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: description}
	}
	resp.Schema = schema.Schema{
		Description: "Look up an existing live authorization binding by its binding id.",
		Attributes: map[string]schema.Attribute{
			"id":              schema.StringAttribute{Required: true, Description: "The binding id (the control-plane physical id)."},
			"target_kind":     computedString("`role`, `named` or `capability`."),
			"definition_id":   computedString("Id of the bound role definition (role bindings)."),
			"capability":      computedString("The bound capability (capability bindings)."),
			"role_name":       computedString("The bound role's name, `<domain>:<role>` (named bindings)."),
			"scope_ref":       computedString("Scope the binding is held at."),
			"environment_ref": computedString("Environment the binding is held in; null for every environment."),
			"until":           computedString("RFC 3339 end of the binding; null for none."),
			"principal": schema.SingleNestedAttribute{
				Computed:    true,
				Description: "The principal that holds the binding.",
				Attributes: map[string]schema.Attribute{
					"kind": computedString("Kind of principal."),
					"ref":  computedString("The principal's id."),
				},
			},
			"where":            schema.StringAttribute{Computed: true, CustomType: jsontypes.NormalizedType{}, Description: "The binding's condition, in the door's normal form."},
			"where_normalized": schema.StringAttribute{Computed: true, CustomType: jsontypes.NormalizedType{}, Description: "The door's form of `where` (the same as `where`)."},
			"except":           schema.SetAttribute{Computed: true, ElementType: types.StringType, Description: "Entries the binding is narrowed by."},
			"actions":          schema.SetAttribute{Computed: true, ElementType: types.StringType, Description: "The actions the binding resolves to, as the service reports them."},
			"resolution_state": computedString("The binding's resolution state, as the service reports it."),
		},
	}
}

func (d *authorizationBindingDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (d *authorizationBindingDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := d.client.Read(ctx, authorizationBindingKind, id.ValueString())
	if err != nil {
		addBindingError(&resp.Diagnostics, err, "Failed to read authorization binding", "")
		return
	}
	data := authorizationBindingModel{
		ID:              id,
		Where:           jsontypes.NewNormalizedNull(),
		WhereNormalized: jsontypes.NewNormalizedNull(),
		Except:          types.SetNull(types.StringType),
	}
	data.applyReadback(res.Spec, res.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
