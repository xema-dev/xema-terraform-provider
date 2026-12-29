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
	_ datasource.DataSource              = (*workspaceImageVariantDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*workspaceImageVariantDataSource)(nil)
)

type workspaceImageVariantDataSource struct {
	client *client.Client
}

// NewWorkspaceImageVariantDataSource is the factory registered with the provider.
func NewWorkspaceImageVariantDataSource() datasource.DataSource {
	return &workspaceImageVariantDataSource{}
}

type workspaceImageVariantModel struct {
	ID             types.String `tfsdk:"id"`
	Slug           types.String `tfsdk:"slug"`
	Status         types.String `tfsdk:"status"`
	BuiltAt        types.String `tfsdk:"built_at"`
	BootImageClass types.String `tfsdk:"boot_image_class"`
}

func (d *workspaceImageVariantDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_image_variant"
}

func (d *workspaceImageVariantDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: description}
	}
	resp.Schema = schema.Schema{
		Description: "A workspace image variant of the organization by slug, from container-registry-api. It needs " +
			"the provider's `org` and `api_base_url`. The read does not admit a machine login yet.",
		Attributes: map[string]schema.Attribute{
			"slug":             schema.StringAttribute{Required: true, Description: "The variant's name."},
			"id":               computed("The id of the variant."),
			"status":           computed("The build status."),
			"built_at":         computed("When the last successful build was made; null before one."),
			"boot_image_class": computed("The boot image class of the variant, when it is on a boot image."),
		},
	}
}

func (d *workspaceImageVariantDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (d *workspaceImageVariantDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg workspaceImageVariantModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := cfg.Slug.ValueString()
	variants, err := d.client.ListWorkspaceImageVariants(ctx)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to read the variant "+slug)
		return
	}
	for _, v := range variants {
		if v.Slug != slug {
			continue
		}
		orNull := func(s *string) types.String {
			if s == nil {
				return types.StringNull()
			}
			return types.StringValue(*s)
		}
		cfg.ID = types.StringValue(v.ID)
		cfg.Status = types.StringValue(v.Status)
		cfg.BuiltAt = orNull(v.BuiltAt)
		cfg.BootImageClass = orNull(v.BootImageClass)
		resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
		return
	}
	resp.Diagnostics.AddError("No such variant", "The organization has no workspace image variant "+slug+".")
}
