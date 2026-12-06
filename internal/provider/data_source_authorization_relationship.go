// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ datasource.DataSource              = (*authorizationRelationshipDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*authorizationRelationshipDataSource)(nil)
)

type authorizationRelationshipDataSource struct {
	client *client.Client
}

// NewAuthorizationRelationshipDataSource is the factory registered with the provider.
func NewAuthorizationRelationshipDataSource() datasource.DataSource {
	return &authorizationRelationshipDataSource{}
}

func (d *authorizationRelationshipDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_authorization_relationship"
}

func (d *authorizationRelationshipDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: description}
	}
	resp.Schema = schema.Schema{
		Description: "Look up an existing authorization relationship (an admin-assigned relation) by its assignment id.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Required: true, Description: "The assignment id (the control-plane physical id)."},
			"object": schema.SingleNestedAttribute{
				Computed:    true,
				Description: "The object the relation is granted on.",
				Attributes: map[string]schema.Attribute{
					"type": computedString("The object type, as its biome declares it."),
					"id":   computedString("The org-qualified object id `<orgId>|<id>`."),
				},
			},
			"relation": computedString("The relation granted."),
			"subject": schema.SingleNestedAttribute{
				Computed:    true,
				Description: "Who the relation is granted to.",
				Attributes: map[string]schema.Attribute{
					"kind": computedString("Kind of subject: `member`, `team` or `org-guests`."),
					"ref":  computedString("The user id for `member` or the team id for `team`; null for `org-guests`."),
				},
			},
			"expires_at":  computedString("RFC 3339 date-time after which the assignment ends; null for none."),
			"assigned_by": computedString("Who made the assignment, as the service reports it."),
			"assigned_at": computedString("When the assignment was made, as the service reports it."),
		},
	}
}

func (d *authorizationRelationshipDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (d *authorizationRelationshipDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := d.client.Read(ctx, authorizationRelationshipKind, id.ValueString())
	if err != nil {
		addRelationshipError(&resp.Diagnostics, err, "Failed to read authorization relationship")
		return
	}
	data := authorizationRelationshipModel{ID: id, ExpiresAt: types.StringNull()}
	data.applyReadback(res.Spec, res.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
