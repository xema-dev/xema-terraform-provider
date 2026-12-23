// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// authorizationRelationshipKind is the XemaResourceKind wire value for authorization relationships.
const authorizationRelationshipKind = "authorization-relationship"

const (
	relationshipSubjectMember    = "member"
	relationshipSubjectTeam      = "team"
	relationshipSubjectOrgGuests = "org-guests"

	// relationshipAlreadyExistsCode is the 409 the control plane answers when the assignment already stands.
	relationshipAlreadyExistsCode = "AUTHORIZATION_RELATIONSHIP_ALREADY_EXISTS"
	// relationshipShortensAccessCode is the 409 for an end earlier than that of the access already held.
	relationshipShortensAccessCode = "expiry_shortens_access"
)

var relationshipSubjectKinds = []string{relationshipSubjectMember, relationshipSubjectTeam, relationshipSubjectOrgGuests}

var (
	_ resource.Resource                   = (*authorizationRelationshipResource)(nil)
	_ resource.ResourceWithConfigure      = (*authorizationRelationshipResource)(nil)
	_ resource.ResourceWithImportState    = (*authorizationRelationshipResource)(nil)
	_ resource.ResourceWithValidateConfig = (*authorizationRelationshipResource)(nil)
)

type authorizationRelationshipResource struct {
	client *client.Client
}

// NewAuthorizationRelationshipResource is the factory registered with the provider.
func NewAuthorizationRelationshipResource() resource.Resource {
	return &authorizationRelationshipResource{}
}

type authorizationRelationshipObjectModel struct {
	Type types.String `tfsdk:"type"`
	ID   types.String `tfsdk:"id"`
}

type authorizationRelationshipSubjectModel struct {
	Kind types.String `tfsdk:"kind"`
	Ref  types.String `tfsdk:"ref"`
}

// authorizationRelationshipModel mirrors the authorization-relationship kind
// spec. The server has no update, so every user attribute replaces the
// resource. AssignedBy and AssignedAt are the service's observed state.
type authorizationRelationshipModel struct {
	ID         types.String                           `tfsdk:"id"`
	Object     *authorizationRelationshipObjectModel  `tfsdk:"object"`
	Relation   types.String                           `tfsdk:"relation"`
	Subject    *authorizationRelationshipSubjectModel `tfsdk:"subject"`
	ExpiresAt  types.String                           `tfsdk:"expires_at"`
	AssignedBy types.String                           `tfsdk:"assigned_by"`
	AssignedAt types.String                           `tfsdk:"assigned_at"`
}

func (r *authorizationRelationshipResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_authorization_relationship"
}

func (r *authorizationRelationshipResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	computed := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Description: "One admin-assignable relation granted to one member, one team or the organization's guests on one " +
			"object of the organization: the same grant an org admin makes in the console's Authorization screen. " +
			"It ends with the member's membership or the team, the object, or `expires_at`. An assignment cannot be " +
			"updated, so any change replaces it. A create over a share (or a guest default) of the same object, " +
			"relation and subject adopts it: the assignment ends at the later of the two ends, and a destroy also ends " +
			"the access the sharer gave. It is refused (409 `expiry_shortens_access`) if `expires_at` would end that " +
			"access sooner. An assignment an admin already made is not adopted (409); import it by assignment id. " +
			"A refusal (403, 404, 409, 422) is final and is not retried.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The assignment id (the control-plane physical id).",
				PlanModifiers: computed,
			},
			"object": schema.SingleNestedAttribute{
				Required:      true,
				Description:   "The object the relation is granted on.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplace()},
				Attributes: map[string]schema.Attribute{
					"type": schema.StringAttribute{
						Required:    true,
						Description: "The object type, as its biome declares it, e.g. `app-platform_application`.",
					},
					"id": schema.StringAttribute{
						Required:    true,
						Description: "The org-qualified object id `<orgId>|<id>`.",
					},
				},
			},
			"relation": schema.StringAttribute{
				Required:      true,
				Description:   "An admin-assignable relation of the object type, e.g. `granted_user`.",
				PlanModifiers: replace,
			},
			"subject": schema.SingleNestedAttribute{
				Required:      true,
				Description:   "Who the relation is granted to.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplace()},
				Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{
						Required:    true,
						Description: "Kind of subject: `member`, `team` or `org-guests`.",
					},
					"ref": schema.StringAttribute{
						Optional:    true,
						Description: "The user id for `member` or the team id for `team`; refused for `org-guests`.",
					},
				},
			},
			"expires_at": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "RFC 3339 date-time after which the assignment ends. Left unset, a privileged or elevated " +
					"relation ends at the longest the organization allows, and the provider reads that back; other " +
					"relations have no end. A configured value that changes replaces the assignment.",
				// State is used first, so an unset value that the door filled is not a change to replace.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"assigned_by": schema.StringAttribute{
				Computed:      true,
				Description:   "Who made the assignment, as the service reports it.",
				PlanModifiers: computed,
			},
			"assigned_at": schema.StringAttribute{
				Computed:      true,
				Description:   "When the assignment was made, as the service reports it.",
				PlanModifiers: computed,
			},
		},
	}
}

func (r *authorizationRelationshipResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// ValidateConfig checks what is knowable before any call: the subject kind and
// its ref (required for a member or a team, refused for the org's guests). The
// control plane stays the judge of everything else.
func (r *authorizationRelationshipResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var kind, ref types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("subject").AtName("kind"), &kind)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("subject").AtName("ref"), &ref)...)
	if resp.Diagnostics.HasError() || !known(kind) {
		return
	}
	refPath := path.Root("subject").AtName("ref")
	switch kind.ValueString() {
	case relationshipSubjectMember, relationshipSubjectTeam:
		if ref.IsNull() || (!ref.IsUnknown() && strings.TrimSpace(ref.ValueString()) == "") {
			what := "the user id"
			if kind.ValueString() == relationshipSubjectTeam {
				what = "the team id"
			}
			resp.Diagnostics.AddAttributeError(refPath, "Missing subject ref",
				fmt.Sprintf("subject.kind %q requires subject.ref, %s.", kind.ValueString(), what))
		}
	case relationshipSubjectOrgGuests:
		if !ref.IsNull() {
			resp.Diagnostics.AddAttributeError(refPath, "Conflicting subject ref",
				fmt.Sprintf("subject.kind %q takes no subject.ref.", relationshipSubjectOrgGuests))
		}
	default:
		resp.Diagnostics.AddAttributeError(path.Root("subject").AtName("kind"), "Invalid subject kind",
			fmt.Sprintf("subject.kind must be one of %v, got %q.", relationshipSubjectKinds, kind.ValueString()))
	}
}

func (m authorizationRelationshipModel) toSpec() map[string]any {
	spec := map[string]any{"relation": m.Relation.ValueString()}
	if m.Object != nil {
		spec["object"] = map[string]any{
			"type": m.Object.Type.ValueString(),
			"id":   m.Object.ID.ValueString(),
		}
	}
	if m.Subject != nil {
		subject := map[string]any{"kind": m.Subject.Kind.ValueString()}
		switch m.Subject.Kind.ValueString() {
		case relationshipSubjectMember:
			subject["userId"] = m.Subject.Ref.ValueString()
		case relationshipSubjectTeam:
			subject["teamId"] = m.Subject.Ref.ValueString()
		}
		spec["subject"] = subject
	}
	if v := optString(m.ExpiresAt); v != "" {
		spec["expiresAt"] = v
	}
	return spec
}

// observed reads a field the service reports, from the spec or, failing that, the status.
func observed(spec, status map[string]any, key string) string {
	if v := specString(spec, key); v != "" {
		return v
	}
	return specString(status, key)
}

// applyReadback sets the model from the server's spec and status. The declared
// `expires_at` is kept when the server's value is the same instant.
func (m *authorizationRelationshipModel) applyReadback(spec, status map[string]any) {
	object, _ := spec["object"].(map[string]any)
	m.Object = &authorizationRelationshipObjectModel{
		Type: types.StringValue(specString(object, "type")),
		ID:   types.StringValue(specString(object, "id")),
	}
	m.Relation = types.StringValue(specString(spec, "relation"))

	subject, _ := spec["subject"].(map[string]any)
	kind := specString(subject, "kind")
	ref := ""
	switch kind {
	case relationshipSubjectMember:
		ref = specString(subject, "userId")
	case relationshipSubjectTeam:
		ref = specString(subject, "teamId")
	}
	m.Subject = &authorizationRelationshipSubjectModel{Kind: types.StringValue(kind), Ref: strOrNull(ref)}

	live := specString(spec, "expiresAt")
	if live == "" || !known(m.ExpiresAt) || !sameInstant(live, m.ExpiresAt.ValueString()) {
		m.ExpiresAt = strOrNull(live)
	}
	m.AssignedBy = strOrNull(observed(spec, status, "assignedBy"))
	m.AssignedAt = strOrNull(observed(spec, status, "assignedAt"))
}

// addRelationshipError maps a control-plane refusal to the diagnostic the user acts on.
func addRelationshipError(diags *diag.Diagnostics, err error, summary string) {
	if e := client.AsAPIError(err, relationshipAlreadyExistsCode); e != nil && e.Status == 409 {
		diags.AddError("Authorization relationship already exists", fmt.Sprintf(
			"The assignment already stands (%s): %s. It was not created by this configuration, so it is not adopted. "+
				"Import it with `terraform import xema_authorization_relationship.<name> <assignment-id>`, using its assignment id, "+
				"or end it first.", e.Code, e.Text()))
		return
	}
	if e := client.AsAPIError(err, relationshipShortensAccessCode); e != nil && e.Status == 409 {
		diags.AddError("Authorization relationship would shorten existing access", fmt.Sprintf(
			"The subject already has this access, and `expires_at` would end it sooner (%s): %s. Nothing was written. "+
				"This is final and is not retried. End or change the existing share first, or remove `expires_at` or set it "+
				"no earlier than the share's end.", e.Code, e.Text()))
		return
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case 403:
			diags.AddError("The configured credential may not make this assignment", fmt.Sprintf(
				"The assignment was refused (%s): %s. This is final and is not retried. %s",
				apiErr.Code, apiErr.Text(), forbiddenHint(apiErr.Code)))
			return
		case 404, 409, 422:
			diags.AddError(summary, fmt.Sprintf(
				"The assignment was refused (%d %s): %s. This is final and is not retried.",
				apiErr.Status, apiErr.Code, apiErr.Text()))
			return
		}
	}
	diags.AddError(summary, err.Error())
}

func (r *authorizationRelationshipResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan authorizationRelationshipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	handle, err := r.client.Create(ctx, authorizationRelationshipKind, plan.toSpec())
	if err != nil {
		addRelationshipError(&resp.Diagnostics, err, "Failed to create authorization relationship")
		return
	}
	warnRefusal(&resp.Diagnostics, handle.Refusal)
	plan.ID = types.StringValue(handle.PhysicalID)

	res, err := r.client.Read(ctx, authorizationRelationshipKind, handle.PhysicalID)
	if err != nil {
		// The assignment exists. Keep it in state (id and the planned attributes) so
		// Terraform taints it and the next apply ends and recreates it: a create does
		// not adopt an admin's assignment, so an untracked one would only meet a 409 on retry.
		plan.AssignedBy = types.StringNull()
		plan.AssignedAt = types.StringNull()
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		addRelationshipError(&resp.Diagnostics, err, "Failed to read authorization relationship after create")
		return
	}
	plan.applyReadback(res.Spec, res.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *authorizationRelationshipResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state authorizationRelationshipModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Read(ctx, authorizationRelationshipKind, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		addRelationshipError(&resp.Diagnostics, err, "Failed to read authorization relationship")
		return
	}
	state.applyReadback(res.Spec, res.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never planned: every attribute requires replacement. It refuses
// rather than write, as the control-plane kind does.
func (r *authorizationRelationshipResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Authorization relationships are immutable",
		"An assignment has no field to change; a different object, relation, subject or end replaces the resource.")
}

// Delete ends the assignment; one that is already gone is done.
func (r *authorizationRelationshipResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state authorizationRelationshipModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete(ctx, authorizationRelationshipKind, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		addRelationshipError(&resp.Diagnostics, err, "Failed to end authorization relationship")
	}
}

func (r *authorizationRelationshipResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
