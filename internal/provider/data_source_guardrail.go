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
	_ datasource.DataSource              = (*guardrailDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*guardrailDataSource)(nil)
)

type guardrailDataSource struct {
	client *client.Client
}

// NewGuardrailDataSource is the factory registered with the provider.
func NewGuardrailDataSource() datasource.DataSource {
	return &guardrailDataSource{}
}

func (d *guardrailDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_guardrail"
}

func (d *guardrailDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: description}
	}
	resp.Schema = schema.Schema{
		Description: "Look up an existing live guardrail the organization set, by its guardrail id.",
		Attributes: map[string]schema.Attribute{
			"id":        schema.StringAttribute{Required: true, Description: "The guardrail id (the control-plane physical id)."},
			"scope_ref": computedString("Space ref the guardrail binds at."),
			"effect":    computedString("`deny`, `ask`, `cap` or `require`; `cap` is a boundary."),
			"applies": schema.SingleNestedAttribute{
				Computed:    true,
				Description: "What the guardrail applies to.",
				Attributes: map[string]schema.Attribute{
					"actions": schema.SetAttribute{Computed: true, ElementType: types.StringType, Description: "The actions (globs) it applies to."},
					"principals": schema.SetNestedAttribute{
						Computed:    true,
						Description: "Named principals it applies to; null for every principal.",
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"kind": computedString("Kind of principal."),
								"ref":  computedString("The principal's ref."),
							},
						},
					},
					"subject_kind":    computedString("The kind of subject it is narrowed to; null for every kind."),
					"environment_ref": computedString("The environment it is narrowed to; null for every environment."),
				},
			},
			"parameters": schema.StringAttribute{Computed: true, CustomType: jsontypes.NormalizedType{}, Description: "The effect's parameters as JSON; null for none."},
			"until":      computedString("RFC 3339 end of the guardrail; null for none."),
		},
	}
}

func (d *guardrailDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (d *guardrailDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := d.client.Read(ctx, guardrailKind, id.ValueString())
	if err != nil {
		addGuardrailError(&resp.Diagnostics, err, "Failed to read guardrail")
		return
	}
	data := guardrailModel{ID: id, Parameters: jsontypes.NewNormalizedNull(), Until: types.StringNull()}
	data.applyReadback(res.Spec)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
