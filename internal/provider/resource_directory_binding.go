// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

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

// directoryBindingKind is the XemaResourceKind wire value for the organization's
// directory binding: PUT/GET/DELETE on identity-api upstream. It is a singleton
// per organization: physicalId is the org id and managedKey the fixed `default`.
const directoryBindingKind = "directory-binding"

var (
	directoryMemberClaimKinds = []string{"GROUP", "APP_ROLE"}
	directoryOrgRoles         = []string{"org_owner", "org_admin", "org_member"}

	directoryBiomeRoleAttrTypes = map[string]attr.Type{
		"biome": types.StringType,
		"role":  types.StringType,
	}
	directorySourceAttrTypes = map[string]attr.Type{
		"id":          types.StringType,
		"value":       types.StringType,
		"org_role":    types.StringType,
		"biome_roles": types.SetType{ElemType: types.ObjectType{AttrTypes: directoryBiomeRoleAttrTypes}},
	}
	directoryMemberClaimAttrTypes = map[string]attr.Type{
		"kind":    types.StringType,
		"sources": types.SetType{ElemType: types.ObjectType{AttrTypes: directorySourceAttrTypes}},
	}
)

var (
	_ resource.Resource                = (*directoryBindingResource)(nil)
	_ resource.ResourceWithConfigure   = (*directoryBindingResource)(nil)
	_ resource.ResourceWithImportState = (*directoryBindingResource)(nil)
)

type directoryBindingResource struct {
	client *client.Client
}

// NewDirectoryBindingResource is the factory registered with the provider.
func NewDirectoryBindingResource() resource.Resource {
	return &directoryBindingResource{}
}

// directoryBindingModel mirrors the directory-binding kind spec. The binding is
// one record per organization, so `id` is the org id.
type directoryBindingModel struct {
	ID                  types.String `tfsdk:"id"`
	ProviderRef         types.String `tfsdk:"provider_ref"`
	ApplicationClientID types.String `tfsdk:"application_client_id"`
	MemberClaim         types.Object `tfsdk:"member_claim"`
	SCIMCredentialID    types.String `tfsdk:"scim_credential_id"`
	Authority           types.String `tfsdk:"authority"`
}

// stringOneOfValidator refuses a string outside a closed set at plan time. It is
// written against the framework's validator interface directly: this provider
// does not depend on terraform-plugin-framework-validators.
type stringOneOfValidator struct{ allowed []string }

func (v stringOneOfValidator) Description(context.Context) string {
	return "value must be one of: " + strings.Join(v.allowed, ", ")
}

func (v stringOneOfValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v stringOneOfValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	got := req.ConfigValue.ValueString()
	for _, a := range v.allowed {
		if got == a {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid value",
		fmt.Sprintf("Value must be one of %s; got %q.", strings.Join(v.allowed, ", "), got))
}

// setMinOneValidator refuses an empty set at plan time.
type setMinOneValidator struct{}

func (setMinOneValidator) Description(context.Context) string {
	return "set must have at least 1 element"
}

func (v setMinOneValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (setMinOneValidator) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if len(req.ConfigValue.Elements()) == 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Empty set", "The set must have at least 1 element.")
	}
}

func (r *directoryBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_directory_binding"
}

func (r *directoryBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The organization's directory binding: ties the org to an external identity directory " +
			"(for example Microsoft Entra) and maps directory claim sources to org roles and biome roles. One per organization; " +
			"every change is an in-place update (the write replaces the binding). Destroying it removes " +
			"the binding and leaves existing memberships untouched. Managed through identity-api via the " +
			"control plane. Import with the organization id.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Control-plane physical id of the binding: the organization id.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"provider_ref": schema.StringAttribute{
				Required:    true,
				Description: "Directory provider reference, e.g. `entra:<tenant id>`.",
			},
			"application_client_id": schema.StringAttribute{
				Required:    true,
				Description: "Client id of the directory application the binding trusts.",
			},
			"member_claim": schema.SingleNestedAttribute{
				Required:    true,
				Description: "The directory claim that marks an organization member.",
				Validators:  []validator.Object{memberClaimSourcesValidator{}},
				Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{
						Required:    true,
						Description: "`GROUP` or `APP_ROLE`.",
						Validators:  []validator.String{stringOneOfValidator{allowed: directoryMemberClaimKinds}},
					},
					"sources": schema.SetNestedAttribute{
						Required: true,
						Description: "The claim values that grant membership, one source each (at least one). " +
							"A set: identity-api answers the sources sorted by id, so order never drifts.",
						Validators: []validator.Set{setMinOneValidator{}},
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"id": schema.StringAttribute{
									Optional: true,
									Description: "The source id. For a `GROUP` claim: the group's object id (required). For an `APP_ROLE` claim: the app role's id. " +
										"Set it for both kinds: the control plane refuses a source without an id today, although the schema and identity-api allow an `APP_ROLE` source keyed by its `value` alone.",
								},
								"value": schema.StringAttribute{
									Optional:    true,
									Description: "The claim value, for an `APP_ROLE` claim. Absent for a `GROUP` claim, whose value is the id.",
									Validators:  []validator.String{stringNonEmptyValidator{}},
								},
								"org_role": schema.StringAttribute{
									Optional: true,
									Description: "`org_owner`, `org_admin` or `org_member`: the role this source grants. Absent grants none. " +
										"With role mapping and the membership gate on, a person who holds only sources without `org_role` is decided as `org_member`: an invited admin is lowered to member at sign-in (an owner set by hand is exempt). " +
										"This provider cannot set either switch: on create identity-api turns the gate on, and the mapping on when some source has an `org_role`; an update keeps the stored values.",
									Validators: []validator.String{stringOneOfValidator{allowed: directoryOrgRoles}},
								},
								"biome_roles": schema.SetNestedAttribute{
									Optional: true,
									Description: "The biome roles this source grants, each `{ biome, role }`: the named role `<biome>:<role>`. " +
										"Absent grants none; leave the attribute out rather than setting an empty set. " +
										"A role no installed biome offers grants nothing until it does, and a role its biome does not list as `directoryAssignable` grants nothing, although the apply succeeds. " +
										"Needs a control plane that accepts `biomeRoles`: an older one drops the field, so the apply fails with an inconsistent result, no biome role is granted and the rest of the binding is still written. " +
										"With the membership gate on (the default for a binding this provider creates), an invited or administrator-added member who holds a source is taken over as a directory member at sign-in and gets these roles. " +
										"Only if the gate was switched off outside Terraform do such members need the binding's role mapping to be on to get them.",
									Validators: []validator.Set{setMinOneValidator{}},
									NestedObject: schema.NestedAttributeObject{
										Attributes: map[string]schema.Attribute{
											"biome": schema.StringAttribute{
												Required:    true,
												Description: "The role's biome (its domain), without `:`.",
												Validators:  []validator.String{stringRefPartValidator{}},
											},
											"role": schema.StringAttribute{
												Required:    true,
												Description: "The role's name within the biome, without `:`.",
												Validators:  []validator.String{stringRefPartValidator{}},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			"scim_credential_id": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional uuid of the SCIM credential linked to the binding.",
			},
			"authority": schema.StringAttribute{
				Computed:    true,
				Description: "Read-only: who owns membership, `claims` or `scim`.",
			},
		},
	}
}

func (r *directoryBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

func (m directoryBindingModel) toSpec() map[string]any {
	spec := map[string]any{
		"providerRef":         m.ProviderRef.ValueString(),
		"applicationClientId": m.ApplicationClientID.ValueString(),
	}

	claim := map[string]any{}
	attrs := m.MemberClaim.Attributes()
	if k, ok := attrs["kind"].(types.String); ok {
		claim["kind"] = k.ValueString()
	}
	if set, ok := attrs["sources"].(types.Set); ok {
		sources := make([]any, 0, len(set.Elements()))
		for _, e := range set.Elements() {
			obj, ok := e.(types.Object)
			if !ok {
				continue
			}
			a := obj.Attributes()
			id, _ := a["id"].(types.String)
			source := map[string]any{}
			if optString(id) != "" {
				source["id"] = id.ValueString()
			}
			if value, _ := a["value"].(types.String); optString(value) != "" {
				source["value"] = value.ValueString()
			}
			if role, _ := a["org_role"].(types.String); optString(role) != "" {
				source["orgRole"] = role.ValueString()
			}
			if roles := expandBiomeRoles(a["biome_roles"]); len(roles) > 0 {
				source["biomeRoles"] = roles
			}
			sources = append(sources, source)
		}
		claim["sources"] = sources
	}
	spec["memberClaim"] = claim

	if id := optString(m.SCIMCredentialID); id != "" {
		spec["scimCredentialId"] = id
	}
	return spec
}

// expandBiomeRoles turns the biome_roles set into the wire list, sorted so the
// request is deterministic. A null, unknown or empty set is absent: nil.
func expandBiomeRoles(v attr.Value) []any {
	set, ok := v.(types.Set)
	if !ok || set.IsNull() || set.IsUnknown() {
		return nil
	}
	type pair struct{ biome, role string }
	pairs := make([]pair, 0, len(set.Elements()))
	for _, e := range set.Elements() {
		obj, ok := e.(types.Object)
		if !ok {
			continue
		}
		b, _ := obj.Attributes()["biome"].(types.String)
		r, _ := obj.Attributes()["role"].(types.String)
		pairs = append(pairs, pair{b.ValueString(), r.ValueString()})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].biome != pairs[j].biome {
			return pairs[i].biome < pairs[j].biome
		}
		return pairs[i].role < pairs[j].role
	})
	out := make([]any, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, map[string]any{"biome": p.biome, "role": p.role})
	}
	return out
}

// flattenBiomeRoles reads the wire biomeRoles back into the set. Absent and
// empty both read as null, matching a configuration that leaves it out.
func flattenBiomeRoles(v any) types.Set {
	elemType := types.ObjectType{AttrTypes: directoryBiomeRoleAttrTypes}
	raw, _ := v.([]any)
	if len(raw) == 0 {
		return types.SetNull(elemType)
	}
	elems := make([]attr.Value, 0, len(raw))
	for _, e := range raw {
		entry, _ := e.(map[string]any)
		elems = append(elems, types.ObjectValueMust(directoryBiomeRoleAttrTypes, map[string]attr.Value{
			"biome": types.StringValue(specString(entry, "biome")),
			"role":  types.StringValue(specString(entry, "role")),
		}))
	}
	return types.SetValueMust(elemType, elems)
}

func (m *directoryBindingModel) applyReadback(res *client.Resource) {
	spec := res.Spec
	m.ProviderRef = types.StringValue(specString(spec, "providerRef"))
	m.ApplicationClientID = types.StringValue(specString(spec, "applicationClientId"))

	claim, _ := spec["memberClaim"].(map[string]any)
	raw, _ := claim["sources"].([]any)
	sources := make([]attr.Value, 0, len(raw))
	for _, e := range raw {
		entry, _ := e.(map[string]any)
		id := specString(entry, "id")
		// A value-only app role comes back with its value as its id: read it as absent.
		if specString(claim, "kind") == "APP_ROLE" && id == specString(entry, "value") {
			id = ""
		}
		sources = append(sources, types.ObjectValueMust(directorySourceAttrTypes, map[string]attr.Value{
			"id":          strOrNull(id),
			"value":       strOrNull(specString(entry, "value")),
			"org_role":    strOrNull(specString(entry, "orgRole")),
			"biome_roles": flattenBiomeRoles(entry["biomeRoles"]),
		}))
	}
	m.MemberClaim = types.ObjectValueMust(directoryMemberClaimAttrTypes, map[string]attr.Value{
		"kind":    types.StringValue(specString(claim, "kind")),
		"sources": types.SetValueMust(types.ObjectType{AttrTypes: directorySourceAttrTypes}, sources),
	})

	m.SCIMCredentialID = strOrNull(specString(spec, "scimCredentialId"))
	// The authority is derived by the server and reported in status, never in spec.
	m.Authority = strOrNull(specString(res.Status, "authority"))
}

func (r *directoryBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan directoryBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	handle, err := r.client.Create(ctx, directoryBindingKind, plan.toSpec())
	if err != nil {
		resp.Diagnostics.AddError("Failed to set directory binding", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, handle.Refusal)
	saveCreated(ctx, req.Plan, &resp.State, handle.PhysicalID, &resp.Diagnostics)
	plan.ID = types.StringValue(handle.PhysicalID)

	res, err := r.client.Read(ctx, directoryBindingKind, handle.PhysicalID)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read directory binding after create", err.Error())
		return
	}
	plan.applyReadback(res)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *directoryBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state directoryBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Read(ctx, directoryBindingKind, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read directory binding", err.Error())
		return
	}
	state.applyReadback(res)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *directoryBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan directoryBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Update(ctx, directoryBindingKind, plan.ID.ValueString(), plan.toSpec())
	if err != nil {
		resp.Diagnostics.AddError("Failed to update directory binding", err.Error())
		return
	}
	warnRefusal(&resp.Diagnostics, res.Refusal)
	plan.applyReadback(res)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *directoryBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state directoryBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete(ctx, directoryBindingKind, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to remove directory binding", err.Error())
	}
}

func (r *directoryBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
