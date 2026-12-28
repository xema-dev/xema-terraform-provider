// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// projectKind is the XemaResourceKind wire value for projects.
const projectKind = "project"

var (
	_ resource.Resource                = (*projectResource)(nil)
	_ resource.ResourceWithConfigure   = (*projectResource)(nil)
	_ resource.ResourceWithImportState = (*projectResource)(nil)
)

type projectResource struct {
	client *client.Client
}

// NewProjectResource is the factory registered with the provider.
func NewProjectResource() resource.Resource {
	return &projectResource{}
}

// projectModel mirrors the project kind spec (name, description, managed key)
// plus the server-owned physical id and whether this resource adopted the
// project, both stored in state.
type projectModel struct {
	ID          types.String `tfsdk:"id"`
	ManagedKey  types.String `tfsdk:"managed_key"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Adopted     types.Bool   `tfsdk:"adopted"`
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Xema project, managed through project-registry-api via the control plane. " +
			"With `managed_key` the project is service-managed: the control plane creates it on the " +
			"caller's behalf, presenting the caller's context to project-registry as a workload, and " +
			"no person is seeded as its member.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Service-minted project id (the control-plane physical id).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"managed_key": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "The project's natural key, `<namespace>:<id>` (for example `forge:gim`), unique per org. " +
					"The create is get-or-create on the key: a project that already holds it is adopted, its " +
					"name and description are set to the configuration, and destroy leaves it in place. The key is fixed at create, so setting or " +
					"changing it replaces the project. The `installation` namespace is reserved and refused. " +
					"Null for a project created without one.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"adopted": schema.BoolAttribute{
				Computed: true,
				Description: "True when the project already existed and this resource took it over (a keyed create that " +
					"found the key held, or an import). Destroy then only removes it from state and leaves the project in " +
					"place; a project this resource created is deleted.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Project name (unique within the org).",
			},
			"description": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Human-readable project description.",
			},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// toSpec is the update spec: the key is fixed at create and never re-sent.
func (m projectModel) toSpec() map[string]any {
	spec := map[string]any{"name": m.Name.ValueString()}
	if d := optString(m.Description); d != "" {
		spec["description"] = d
	}
	return spec
}

// toCreateSpec adds the managed key, when one is configured, to the spec.
func (m projectModel) toCreateSpec() map[string]any {
	spec := m.toSpec()
	if k := optString(m.ManagedKey); k != "" {
		spec["managedKey"] = k
	}
	return spec
}

// fromResource copies the server's view into the model.
func (m *projectModel) fromResource(res *client.Resource) {
	m.ManagedKey = strOrNull(res.ManagedKey)
	m.Name = types.StringValue(specString(res.Spec, "name"))
	m.Description = strOrNull(specString(res.Spec, "description"))
}

// differsFrom reports whether the read-back project carries a name or a
// configured description other than the plan's.
func (m projectModel) differsFrom(res *client.Resource) bool {
	if specString(res.Spec, "name") != m.Name.ValueString() {
		return true
	}
	if m.Description.IsNull() || m.Description.IsUnknown() {
		return false
	}
	return specString(res.Spec, "description") != m.Description.ValueString()
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A keyed create is get-or-create, and its answer does not say which one it was,
	// so the key is looked up first: a project that already holds it is adopted.
	key := optString(plan.ManagedKey)
	adopted := false
	if key != "" {
		held, err := r.client.ListByManagedKey(ctx, projectKind, key)
		if err != nil {
			resp.Diagnostics.AddError("Failed to look up the managed key", err.Error())
			return
		}
		for _, p := range held {
			adopted = adopted || p.ManagedKey == key
		}
	}
	plan.Adopted = types.BoolValue(adopted)

	handle, err := r.client.Create(ctx, projectKind, plan.toCreateSpec())
	if err != nil {
		resp.Diagnostics.AddError("Failed to create project", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, handle.Refusal)
	plan.ID = types.StringValue(handle.PhysicalID)
	if key != "" && handle.ManagedKey != key {
		resp.Diagnostics.AddError("Project created without its managed key",
			fmt.Sprintf("project %s was answered with managed key %q, not the configured %q.", handle.PhysicalID, handle.ManagedKey, key))
		return
	}
	saveCreated(ctx, req.Plan, &resp.State, handle.PhysicalID, &resp.Diagnostics)
	// Destroying an adopted project leaves it in place, also when a later step fails.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("adopted"), adopted)...)

	res, err := r.client.Read(ctx, projectKind, handle.PhysicalID)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read project after create", err.Error())
		return
	}
	// A keyed create is get-or-create: a project that already held the key is
	// answered unchanged, so its attributes are brought to the configuration.
	if adopted && plan.differsFrom(res) {
		res, err = r.client.Update(ctx, projectKind, handle.PhysicalID, plan.toSpec())
		if err != nil {
			resp.Diagnostics.AddError("Failed to update the adopted project",
				fmt.Sprintf("project %s already held managed key %q; setting its name and description failed: %s", handle.PhysicalID, key, err.Error()))
			return
		}
		warnRefusal(&resp.Diagnostics, res.Refusal)
	}
	if adopted {
		resp.Diagnostics.AddWarning("Adopted an existing project",
			fmt.Sprintf("project %s already held managed key %q, so it was taken over, not created; its name and description are set to the configuration. "+
				"Destroying this resource will leave the project in place.", handle.PhysicalID, key))
	}
	plan.fromResource(res)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Read(ctx, projectKind, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read project", err.Error())
		return
	}

	state.fromResource(res)
	// State written before `adopted` existed holds none: that resource created its project.
	if !known(state.Adopted) {
		state.Adopted = types.BoolValue(false)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Update(ctx, projectKind, plan.ID.ValueString(), plan.toSpec())
	if err != nil {
		resp.Diagnostics.AddError("Failed to update project", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, res.Refusal)
	plan.fromResource(res)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.Adopted.ValueBool() {
		resp.Diagnostics.AddWarning("Project left in place",
			fmt.Sprintf("project %s (managed key %q) was adopted, not created, by this resource: it is removed from state and stays in the org.",
				state.ID.ValueString(), state.ManagedKey.ValueString()))
		return
	}
	if err := r.client.Delete(ctx, projectKind, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete project", err.Error())
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// An imported project was not created by this resource, so destroy leaves it in place.
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("adopted"), true)...)
}
