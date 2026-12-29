// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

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
	_ resource.Resource                = (*orgRuntimeBootImageResource)(nil)
	_ resource.ResourceWithConfigure   = (*orgRuntimeBootImageResource)(nil)
	_ resource.ResourceWithImportState = (*orgRuntimeBootImageResource)(nil)
)

type orgRuntimeBootImageResource struct {
	client *client.Client
}

// NewOrgRuntimeBootImageResource is the factory registered with the provider.
func NewOrgRuntimeBootImageResource() resource.Resource {
	return &orgRuntimeBootImageResource{}
}

type orgRuntimeBootImageModel struct {
	ID             types.String `tfsdk:"id"`
	VariantSlug    types.String `tfsdk:"variant_slug"`
	BuiltAt        types.String `tfsdk:"built_at"`
	ResourceID     types.String `tfsdk:"resource_id"`
	RevisionID     types.String `tfsdk:"revision_id"`
	Digest         types.String `tfsdk:"digest"`
	BootImageClass types.String `tfsdk:"boot_image_class"`
	OrgID          types.String `tfsdk:"org_id"`
}

func (r *orgRuntimeBootImageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_runtime_boot_image"
}

// builtAtReplaceIf replaces the resource when `built_at` names another instant.
// The service does not state it, so an import leaves it null, and declaring it
// then is no replacement. A value not known at plan time is none either: a
// rebuilt variant can keep the same revision, which a replacement would
// withdraw, so Update asks for another plan instead.
func builtAtReplaceIf() planmodifier.String {
	const description = "Requires replacement when `built_at` is another instant."
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull() && !req.PlanValue.IsUnknown() &&
				!sameInstant(req.StateValue.ValueString(), req.PlanValue.ValueString())
		}, description, description)
}

func (r *orgRuntimeBootImageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{
			Computed:      true,
			Description:   description,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	resp.Schema = schema.Schema{
		Description: "A finished build of a workspace image variant, registered as an image a process boots, through " +
			"workspace-orchestrator-api. It needs the provider's `org` and `api_base_url`; the service decides who " +
			"may manage it. Building the variant stays a build step. Destroying withdraws the revision: a process " +
			"running it keeps running. Use `create_before_destroy`, so that a process moves to the new revision " +
			"before the old one is withdrawn.",
		Attributes: map[string]schema.Attribute{
			"id": computed("`<resource id>/<revision id>`, the import id."),
			"variant_slug": schema.StringAttribute{
				Required:      true,
				Description:   "The variant whose build is registered. A change replaces the resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"built_at": schema.StringAttribute{
				Required: true,
				Description: "When the build meant was made (RFC 3339), as the `xema_workspace_image_variant` data " +
					"source gives it. Another instant replaces the resource.",
				Validators:    []validator.String{rfc3339Validator{}},
				PlanModifiers: []planmodifier.String{builtAtReplaceIf()},
			},
			"org_id":           orgIDAttribute(),
			"resource_id":      computed("The image the revision belongs to."),
			"revision_id":      computed("The registered revision."),
			"digest":           computed("The digest of the registered build."),
			"boot_image_class": computed("The boot image class of the build."),
		},
	}
}

func (r *orgRuntimeBootImageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (m *orgRuntimeBootImageModel) apply(rev *client.RuntimeImageRevision) {
	m.ID = types.StringValue(rev.ResourceID + "/" + rev.RevisionID)
	m.ResourceID = types.StringValue(rev.ResourceID)
	m.RevisionID = types.StringValue(rev.RevisionID)
	m.Digest = types.StringValue(rev.Digest)
	m.BootImageClass = types.StringNull()
	if rev.Boot != nil {
		m.BootImageClass = types.StringValue(rev.Boot.BootImageClass)
	}
}

// bootRevision returns the revision of the image, nil when the image or the
// revision is not there.
func bootRevision(ctx context.Context, c *client.Client, resourceID, revisionID string) (*client.RuntimeImageIdentity, *client.RuntimeImageRevision, error) {
	image, err := findImage(ctx, c, func(i client.RuntimeImageIdentity) bool { return i.ResourceID == resourceID })
	if err != nil || image == nil {
		return nil, nil, err
	}
	revisions, err := c.ListRuntimeImageRevisions(ctx, resourceID)
	if err != nil {
		return nil, nil, err
	}
	for i := range revisions {
		if revisions[i].RevisionID == revisionID {
			return image, &revisions[i], nil
		}
	}
	return image, nil, nil
}

func (r *orgRuntimeBootImageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan orgRuntimeBootImageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := plan.VariantSlug.ValueString()
	registered, err := r.client.RegisterRuntimeBootImage(ctx, slug, plan.BuiltAt.ValueString())
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to register the boot image "+slug)
		return
	}
	if registered.Reused {
		resp.Diagnostics.AddWarning("This build was already registered",
			fmt.Sprintf("The revision %s already existed and is now managed by this resource: destroying the "+
				"resource withdraws it.", registered.Revision.RevisionID))
	}
	plan.apply(&registered.Revision)
	plan.OrgID = types.StringValue(r.client.Org())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *orgRuntimeBootImageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state orgRuntimeBootImageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	image, rev, err := bootRevision(ctx, r.client, state.ResourceID.ValueString(), state.RevisionID.ValueString())
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, "Failed to read the boot image "+state.ID.ValueString())
		return
	}
	if rev == nil || rev.Boot == nil {
		addAbsent(r.client, &resp.Diagnostics, "the boot image "+state.ID.ValueString())
		return
	}
	if rev.Boot.WithdrawnAt != nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.OrgID = types.StringValue(r.client.Org())
	// A boot image's slug is its variant's.
	state.VariantSlug = types.StringValue(image.Slug)
	state.apply(rev)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is planned when `built_at` is first declared after an import, written
// another way, or was not known at plan time. It records the declared value and
// changes nothing; another instant needs a new plan, which replaces. After an
// import the declared build must be the imported image: the service does not
// state `built_at`.
func (r *orgRuntimeBootImageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state orgRuntimeBootImageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	if !state.BuiltAt.IsNull() && !sameInstant(state.BuiltAt.ValueString(), plan.BuiltAt.ValueString()) {
		resp.Diagnostics.AddError("The variant was built again",
			"`built_at` was not known when the plan was made. Nothing was changed: apply again.")
		return
	}
	if state.BuiltAt.IsNull() {
		builtAt, registryRef, err := r.currentBuild(ctx, plan.VariantSlug.ValueString())
		if err != nil {
			addGatewayError(&resp.Diagnostics, err, "Failed to read the variant "+plan.VariantSlug.ValueString())
			return
		}
		digest := state.Digest.ValueString()
		if builtAt == "" || !sameInstant(builtAt, plan.BuiltAt.ValueString()) || !strings.HasSuffix(registryRef, "@"+digest) {
			resp.Diagnostics.AddError("`built_at` is not the imported image's build",
				fmt.Sprintf("The variant %s has no build at %s with the digest %s, so it is not recorded. %s",
					plan.VariantSlug.ValueString(), plan.BuiltAt.ValueString(), digest,
					unrecordedBuildAdvice(builtAt, registryRef, digest)))
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// currentBuild returns when the variant was last built and the image that build
// pushed; both are empty when it has no build.
func (r *orgRuntimeBootImageResource) currentBuild(ctx context.Context, slug string) (builtAt, registryRef string, err error) {
	variants, err := r.client.ListWorkspaceImageVariants(ctx)
	if err != nil {
		return "", "", err
	}
	for _, v := range variants {
		if v.Slug == slug && v.BuiltAt != nil && v.RegistryRef != nil {
			return *v.BuiltAt, *v.RegistryRef, nil
		}
	}
	return "", "", nil
}

// unrecordedBuildAdvice says what to do when the declared `built_at` is not the
// imported image's build. It never advises a bare replacement: destroy before
// create withdraws the imported revision, and the create may then be refused.
func unrecordedBuildAdvice(builtAt, registryRef, digest string) string {
	switch {
	case builtAt == "":
		return "The variant has no current build: build it first."
	case strings.HasSuffix(registryRef, "@"+digest):
		return fmt.Sprintf("Set built_at = %q, the variant's current build: it is the imported image.", builtAt)
	default:
		return fmt.Sprintf("The variant's current build is not the imported image. To move to it, set "+
			"built_at = %q, set create_before_destroy = true in the resource's lifecycle, and run "+
			"terraform apply -replace=<address>.", builtAt)
	}
}

// sharedWithNewerBuild reports whether the variant was built again since this
// resource registered it and the newer build is the same image. The service
// gives such a build the revision it already has, so withdrawing it would
// withdraw the newer registration too.
func (r *orgRuntimeBootImageResource) sharedWithNewerBuild(ctx context.Context, state orgRuntimeBootImageModel) (bool, error) {
	if state.BuiltAt.IsNull() {
		return false, nil
	}
	builtAt, registryRef, err := r.currentBuild(ctx, state.VariantSlug.ValueString())
	if err != nil || builtAt == "" {
		return false, err
	}
	return !sameInstant(builtAt, state.BuiltAt.ValueString()) &&
		strings.HasSuffix(registryRef, "@"+state.Digest.ValueString()), nil
}

func (r *orgRuntimeBootImageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state orgRuntimeBootImageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	summary := "Failed to withdraw the boot image " + state.ID.ValueString()
	shared, err := r.sharedWithNewerBuild(ctx, state)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, summary)
		return
	}
	if shared {
		resp.Diagnostics.AddWarning("The revision was not withdrawn",
			fmt.Sprintf("The variant %s was built again and gave the same image, so the revision %s is also the "+
				"newer build's. It is left in place.", state.VariantSlug.ValueString(), state.RevisionID.ValueString()))
		return
	}
	resourceID, revisionID := state.ResourceID.ValueString(), state.RevisionID.ValueString()
	err = r.client.WithdrawRuntimeBootImage(ctx, resourceID, revisionID)
	if err == nil {
		return
	}
	// A refusal for a revision that is already withdrawn is done.
	if _, rev, readErr := bootRevision(ctx, r.client, resourceID, revisionID); readErr == nil && rev != nil &&
		rev.Boot != nil && rev.Boot.WithdrawnAt != nil {
		return
	}
	addGatewayError(&resp.Diagnostics, err, summary)
}

// ImportState takes `<resource id>/<revision id>`.
func (r *orgRuntimeBootImageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resourceID, revisionID, ok := strings.Cut(req.ID, "/")
	if !ok || resourceID == "" || revisionID == "" || strings.Contains(revisionID, "/") {
		resp.Diagnostics.AddError("Invalid import id",
			fmt.Sprintf("The import id must be `<resource id>/<revision id>`; got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("resource_id"), resourceID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("revision_id"), revisionID)...)
}
