// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ datasource.DataSource              = (*executionTargetDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*executionTargetDataSource)(nil)
)

type executionTargetDataSource struct {
	client *client.Client
}

// NewExecutionTargetDataSource is the factory registered with the provider.
func NewExecutionTargetDataSource() datasource.DataSource {
	return &executionTargetDataSource{}
}

func (d *executionTargetDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_execution_target"
}

func (d *executionTargetDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: description}
	}
	resp.Schema = schema.Schema{
		Description: "A place to run the provider's organization can use, by slug: one of its own, else one of the " +
			"platform's. It needs the provider's `api_base_url` and `org`.",
		Attributes: map[string]schema.Attribute{
			"slug":           schema.StringAttribute{Required: true, Description: "The place's name."},
			"id":             computed("The id of the place."),
			"display_name":   computed("The name shown to people."),
			"isolation":      computed("How runs are kept apart."),
			"locality":       computed("Where the place is."),
			"min_trust_tier": computed("The lowest trust tier it takes."),
			"max_trust_tier": computed("The highest trust tier it takes."),
			"allowed_localities": schema.SetAttribute{
				Computed: true, ElementType: types.StringType, Description: "The localities it admits.",
			},
			"labels": schema.MapAttribute{
				Computed: true, ElementType: types.StringType, Description: "Labels of the place.",
			},
			"max_data_classification": computed("The most sensitive data it takes."),
			"is_default": schema.BoolAttribute{
				Computed: true, Description: "Whether it is the default place of its owner.",
			},
			"draining":            schema.BoolAttribute{Computed: true, Description: "Whether it takes no new work."},
			"status":              computed("The status the service reports."),
			"owner_space_kind":    computed("`org` or `system`."),
			"org_id":              computed("The organization the provider speaks for."),
			"operator_kind":       computed("Who operates the place."),
			"credential_delivery": computed("How a runner of the place receives its credential."),
		},
	}
}

func (d *executionTargetDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, operatorScoped, &resp.Diagnostics)
}

func (d *executionTargetDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg executionTargetModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || !orgPlace(d.client, &resp.Diagnostics) {
		return
	}
	slug := cfg.Slug.ValueString()
	places, err := d.client.ListExecutionTargets(ctx)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to read the place "+slug)
		return
	}
	var found *client.ExecutionTarget
	for i := range places {
		p := &places[i]
		if p.Slug != slug {
			continue
		}
		if p.OwnerSpaceKind == spaceKindOrg {
			found = p
			break
		}
		if p.OwnerSpaceKind == spaceKindSystem {
			found = p
		}
	}
	if found == nil {
		resp.Diagnostics.AddError("No such place", fmt.Sprintf("The organization %s is listed no place %s. A machine "+
			"login is listed its organization's own places only.", d.client.Org(), slug))
		return
	}
	cfg.apply(found)
	cfg.OrgID = types.StringValue(d.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}
