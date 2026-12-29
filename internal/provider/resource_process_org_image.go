// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var (
	_ resource.Resource                = (*processOrgImageResource)(nil)
	_ resource.ResourceWithConfigure   = (*processOrgImageResource)(nil)
	_ resource.ResourceWithImportState = (*processOrgImageResource)(nil)
)

var composedImageClasses = []string{"common", "privileged", "web-access", "chromium-jre"}

type processOrgImageResource struct {
	client *client.Client
}

// NewProcessOrgImageResource is the factory registered with the provider.
func NewProcessOrgImageResource() resource.Resource {
	return &processOrgImageResource{}
}

type processOrgImageModel struct {
	Process    types.String `tfsdk:"process"`
	RevisionID types.String `tfsdk:"revision_id"`
	ImageClass types.String `tfsdk:"image_class"`
	OrgID      types.String `tfsdk:"org_id"`
}

func (r *processOrgImageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_process_org_image"
}

func (r *processOrgImageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The boot image one of the organization's processes runs, through biome-host-api. It needs the " +
			"provider's `org` and `api_base_url`; the service decides who may read and select it. Destroying it " +
			"returns the process to the deployment's image. A process managed here must not also follow an " +
			"automatic base update policy, which would move the image and show as drift.",
		Attributes: map[string]schema.Attribute{
			"process": schema.StringAttribute{
				Required:      true,
				Description:   "The process's name, the import id. A change replaces the resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"org_id": orgIDAttribute(),
			"revision_id": schema.StringAttribute{
				Required:    true,
				Description: "The boot image revision it runs.",
			},
			"image_class": schema.StringAttribute{
				Required: true,
				Description: "The image class selected, one of " + strings.Join(composedImageClasses, ", ") +
					". The service does not state it back.",
				Validators: []validator.String{stringOneOfValidator{allowed: composedImageClasses}},
			},
		},
	}
}

func (r *processOrgImageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (r *processOrgImageResource) put(ctx context.Context, m processOrgImageModel, diags *diag.Diagnostics) bool {
	process := m.Process.ValueString()
	if err := r.client.SelectProcessOrgImage(ctx, process, m.RevisionID.ValueString(), m.ImageClass.ValueString()); err != nil {
		addGatewayError(diags, err, "Failed to select the image of "+process)
		return false
	}
	return true
}

// Create selects the image. A process that already runs a selected one is left
// alone: somebody chose it.
func (r *processOrgImageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan processOrgImageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	process := plan.Process.ValueString()
	current, err := r.client.ProcessOrgImageOf(ctx, process)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to read the process "+process)
		return
	}
	if current != nil && current.RevisionID != plan.RevisionID.ValueString() {
		resp.Diagnostics.AddError("The process "+process+" already runs a selected image",
			"It runs the revision "+current.RevisionID+", and Terraform does not replace that by itself. To manage "+
				"it, import it: terraform import <address> "+process)
		return
	}
	if !r.put(ctx, plan, &resp.Diagnostics) {
		return
	}
	plan.OrgID = types.StringValue(r.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *processOrgImageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state processOrgImageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	process := state.Process.ValueString()
	current, err := r.client.ProcessOrgImageOf(ctx, process)
	var apiErr *client.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.Code == client.CodeProcessNotFound:
		addAbsent(r.client, &resp.Diagnostics, "the process "+process)
		return
	case err != nil:
		addGatewayError(&resp.Diagnostics, err, "Failed to read the process "+process)
		return
	case current == nil:
		resp.State.RemoveResource(ctx)
		return
	}
	if current.ReasonCode != "" {
		resp.Diagnostics.AddWarning("The selected image can no longer be started",
			"The revision "+current.RevisionID+" of "+process+" is "+current.ReasonCode+
				"; a running process keeps the image.")
	}
	state.RevisionID = types.StringValue(current.RevisionID)
	state.OrgID = types.StringValue(r.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *processOrgImageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state processOrgImageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) || !r.put(ctx, plan, &resp.Diagnostics) {
		return
	}
	plan.OrgID = types.StringValue(r.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *processOrgImageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state processOrgImageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	process := state.Process.ValueString()
	err := r.client.RemoveProcessOrgImage(ctx, process)
	if err == nil {
		return
	}
	addGatewayError(&resp.Diagnostics, err, "Failed to remove the image of "+process)
}

// ImportState takes the process name.
func (r *processOrgImageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("process"), req, resp)
}
