// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	_ resource.Resource                = (*orgRuntimeImageResource)(nil)
	_ resource.ResourceWithConfigure   = (*orgRuntimeImageResource)(nil)
	_ resource.ResourceWithImportState = (*orgRuntimeImageResource)(nil)
)

type orgRuntimeImageResource struct {
	client *client.Client
}

// NewOrgRuntimeImageResource is the factory registered with the provider.
func NewOrgRuntimeImageResource() resource.Resource {
	return &orgRuntimeImageResource{}
}

type orgRuntimeImageModel struct {
	ID                               types.String `tfsdk:"id"`
	Slug                             types.String `tfsdk:"slug"`
	Repository                       types.String `tfsdk:"repository"`
	Digest                           types.String `tfsdk:"digest"`
	RegistryCredentialBindingID      types.String `tfsdk:"registry_credential_binding_id"`
	AcknowledgedRelinquishedControls types.Set    `tfsdk:"acknowledged_relinquished_controls"`
	RevisionID                       types.String `tfsdk:"revision_id"`
	OrgID                            types.String `tfsdk:"org_id"`
}

func (r *orgRuntimeImageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_runtime_image"
}

func (r *orgRuntimeImageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A worker image of the organization, through workspace-orchestrator-api: the declared " +
			"repository and digest are its stable release. It needs the provider's `org` and `api_base_url`; the " +
			"service decides who may manage it. An image that already has a release is never adopted: import it. " +
			"Destroying retires the image.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The image's resource id, the import id.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"slug": schema.StringAttribute{
				Required:      true,
				Description:   "The image's name in the organization. A change replaces the image.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"repository": schema.StringAttribute{
				Required:    true,
				Description: "The bare repository, without tag or digest.",
			},
			"digest": schema.StringAttribute{
				Required:    true,
				Description: "The image digest, `sha256:...`.",
			},
			"registry_credential_binding_id": schema.StringAttribute{
				Optional:    true,
				Description: "The credential binding the registry is pulled with; unset for none.",
			},
			"acknowledged_relinquished_controls": schema.SetAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "The platform controls a contained image gives up; exactly the set the service names.",
				Validators:  []validator.Set{setMinOneValidator{}},
			},
			"org_id": orgIDAttribute(),
			"revision_id": schema.StringAttribute{
				Computed:    true,
				Description: "The revision that is the stable release.",
			},
		},
	}
}

func (r *orgRuntimeImageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// stableRelease is the newest entry of an image's history, nil when it has none.
func stableRelease(ctx context.Context, c *client.Client, id string) (*client.RuntimeImageRelease, error) {
	history, err := c.ListRuntimeImageReleases(ctx, id)
	if err != nil {
		return nil, err
	}
	var newest *client.RuntimeImageRelease
	for i := range history {
		if newest == nil || history[i].ChannelVersion > newest.ChannelVersion {
			newest = &history[i]
		}
	}
	return newest, nil
}

// findImage returns the organization's image that match accepts, nil when none.
func findImage(ctx context.Context, c *client.Client, match func(client.RuntimeImageIdentity) bool) (*client.RuntimeImageIdentity, error) {
	images, err := c.ListRuntimeImages(ctx)
	if err != nil {
		return nil, err
	}
	for i := range images {
		if match(images[i]) {
			return &images[i], nil
		}
	}
	return nil, nil
}

// registrationKey names one registration: the declared content after the
// release it follows. A repeat of the same call replays it, and a content that
// was released before and replaced since is registered again.
func registrationKey(body client.RegisterRuntimeImage, after *client.RuntimeImageRelease) string {
	release := ""
	if after != nil {
		release = after.ReleaseSetID
	}
	// Marshalling strings and string slices cannot fail.
	raw, _ := json.Marshal([]any{body.Slug, body.Repository, body.Digest, body.RegistryCredentialBindingID,
		body.AcknowledgedRelinquishedControls, release})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// register releases the planned content and sets the computed attributes.
func (r *orgRuntimeImageResource) register(ctx context.Context, plan *orgRuntimeImageModel, after *client.RuntimeImageRelease) error {
	body := client.RegisterRuntimeImage{
		Slug:                        plan.Slug.ValueString(),
		Repository:                  plan.Repository.ValueString(),
		Digest:                      plan.Digest.ValueString(),
		RegistryCredentialBindingID: optString(plan.RegistryCredentialBindingID),
	}
	if diags := plan.AcknowledgedRelinquishedControls.ElementsAs(ctx, &body.AcknowledgedRelinquishedControls, false); diags.HasError() {
		return fmt.Errorf("acknowledged_relinquished_controls: %v", diags)
	}
	sort.Strings(body.AcknowledgedRelinquishedControls)
	body.IdempotencyKey = registrationKey(body, after)
	registered, err := r.client.RegisterRuntimeImage(ctx, body)
	if err != nil {
		return err
	}
	if registered.Settlement.Outcome != client.RuntimeImageReleased {
		reason := ""
		if registered.Settlement.LastError != nil {
			reason = ": " + *registered.Settlement.LastError
		}
		return fmt.Errorf("the revision %s is registered but is not the stable release (%s)%s. Apply again to ask "+
			"once more; if it is released later, import the image",
			registered.Revision.RevisionID, registered.Settlement.Outcome, reason)
	}
	plan.ID = types.StringValue(registered.Identity.ResourceID)
	plan.OrgID = types.StringValue(r.client.Org())
	plan.RevisionID = types.StringValue(registered.Revision.RevisionID)
	return nil
}

func (r *orgRuntimeImageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan orgRuntimeImageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := plan.Slug.ValueString()
	summary := "Failed to register the image " + slug
	existing, err := findImage(ctx, r.client, func(i client.RuntimeImageIdentity) bool {
		return i.Slug == slug && i.Purpose == client.RuntimeImagePurposeWorker
	})
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, summary)
		return
	}
	var after *client.RuntimeImageRelease
	if existing != nil {
		if after, err = stableRelease(ctx, r.client, existing.ResourceID); err != nil {
			addGatewayError(&resp.Diagnostics, err, summary)
			return
		}
		if after != nil && !after.Retired {
			resp.Diagnostics.AddError("The image "+slug+" already has a release",
				fmt.Sprintf("Somebody released it, or an earlier apply whose answer was lost or whose release settled late. "+
					"Terraform does not replace a release by itself. To manage it, import it: terraform import "+
					"<address> %s", existing.ResourceID))
			return
		}
	}
	if err := r.register(ctx, &plan, after); err != nil {
		addGatewayError(&resp.Diagnostics, err, summary)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *orgRuntimeImageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state orgRuntimeImageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	id := state.ID.ValueString()
	summary := "Failed to read the image " + id
	image, err := findImage(ctx, r.client, func(i client.RuntimeImageIdentity) bool { return i.ResourceID == id })
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, summary)
		return
	}
	if image == nil {
		addAbsent(r.client, &resp.Diagnostics, "the image "+id)
		return
	}
	if image.Purpose != client.RuntimeImagePurposeWorker {
		resp.Diagnostics.AddError(summary, "It is a process boot image: use xema_org_runtime_boot_image.")
		return
	}
	release, err := stableRelease(ctx, r.client, id)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, summary)
		return
	}
	if release == nil {
		addAbsent(r.client, &resp.Diagnostics, "a release of the image "+id)
		return
	}
	if release.Retired {
		resp.State.RemoveResource(ctx)
		return
	}
	revisions, err := r.client.ListRuntimeImageRevisions(ctx, id)
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, summary)
		return
	}
	for i := range revisions {
		rev := &revisions[i]
		if rev.RevisionID != release.RevisionID {
			continue
		}
		state.Slug = types.StringValue(image.Slug)
		state.Repository = types.StringValue(rev.Repository)
		state.Digest = types.StringValue(rev.Digest)
		state.RegistryCredentialBindingID = types.StringNull()
		if rev.RegistryCredentialBindingID != nil {
			state.RegistryCredentialBindingID = types.StringValue(*rev.RegistryCredentialBindingID)
		}
		controls := make([]attr.Value, len(rev.AcknowledgedRelinquishedControls))
		for j, v := range rev.AcknowledgedRelinquishedControls {
			controls[j] = types.StringValue(v)
		}
		state.AcknowledgedRelinquishedControls = types.SetValueMust(types.StringType, controls)
		state.RevisionID = types.StringValue(rev.RevisionID)
		state.OrgID = types.StringValue(r.client.Org())
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}
	resp.Diagnostics.AddError(summary, "The service does not list the released revision "+release.RevisionID+".")
}

func (r *orgRuntimeImageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state orgRuntimeImageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	summary := "Failed to release the image " + plan.Slug.ValueString()
	after, err := stableRelease(ctx, r.client, state.ID.ValueString())
	if err == nil {
		err = r.register(ctx, &plan, after)
	}
	if err != nil {
		addGatewayError(&resp.Diagnostics, err, summary)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *orgRuntimeImageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state orgRuntimeImageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !sameOrg(r.client, state.OrgID, &resp.Diagnostics) {
		return
	}
	id := state.ID.ValueString()
	err := r.client.RetireRuntimeImage(ctx, id)
	if err == nil {
		return
	}
	// A refusal for an image that is already retired is done.
	if release, readErr := stableRelease(ctx, r.client, id); readErr == nil && release != nil && release.Retired {
		return
	}
	addGatewayError(&resp.Diagnostics, err, "Failed to retire the image "+state.Slug.ValueString())
}

// ImportState takes the image's resource id.
func (r *orgRuntimeImageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
