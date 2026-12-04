// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// authorizationBindingKind is the XemaResourceKind wire value for authorization bindings.
const authorizationBindingKind = "authorization-binding"

const (
	bindingTargetRole       = "role"
	bindingTargetCapability = "capability"

	// bindingAlreadyExistsCode is the 409 the control plane answers when a create would have adopted a live binding.
	bindingAlreadyExistsCode = "AUTHORIZATION_BINDING_ALREADY_EXISTS"
	// bindingHeldWidening is the resolution state of a binding that exists but is held.
	bindingHeldWidening = "held_widening"
	// maxBindingExcept is the door's cap on `except`.
	maxBindingExcept = 64
)

var (
	bindingTargetKinds = []string{bindingTargetRole, bindingTargetCapability}
	bindingPrincipals  = []string{"membership", "team", "subject", "principal_set"}
)

var (
	_ resource.Resource                   = (*authorizationBindingResource)(nil)
	_ resource.ResourceWithConfigure      = (*authorizationBindingResource)(nil)
	_ resource.ResourceWithImportState    = (*authorizationBindingResource)(nil)
	_ resource.ResourceWithValidateConfig = (*authorizationBindingResource)(nil)
	_ resource.ResourceWithMoveState      = (*authorizationBindingResource)(nil)
)

type authorizationBindingResource struct {
	client *client.Client
}

// NewAuthorizationBindingResource is the factory registered with the provider.
func NewAuthorizationBindingResource() resource.Resource {
	return &authorizationBindingResource{}
}

type authorizationBindingPrincipalModel struct {
	Kind types.String `tfsdk:"kind"`
	Ref  types.String `tfsdk:"ref"`
}

// authorizationBindingModel mirrors the authorization-binding kind spec. The
// server has no update, so every user attribute replaces the resource.
// WhereNormalized is the door's last observed read-back of `where` (see
// applyReadback); Actions and ResolutionState are the service's observed state.
type authorizationBindingModel struct {
	ID              types.String                        `tfsdk:"id"`
	TargetKind      types.String                        `tfsdk:"target_kind"`
	DefinitionID    types.String                        `tfsdk:"definition_id"`
	Capability      types.String                        `tfsdk:"capability"`
	Principal       *authorizationBindingPrincipalModel `tfsdk:"principal"`
	ScopeRef        types.String                        `tfsdk:"scope_ref"`
	EnvironmentRef  types.String                        `tfsdk:"environment_ref"`
	Until           types.String                        `tfsdk:"until"`
	Where           jsontypes.Normalized                `tfsdk:"where"`
	WhereNormalized jsontypes.Normalized                `tfsdk:"where_normalized"`
	Except          types.Set                           `tfsdk:"except"`
	Actions         types.Set                           `tfsdk:"actions"`
	ResolutionState types.String                        `tfsdk:"resolution_state"`
}

func (r *authorizationBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_authorization_binding"
}

func (r *authorizationBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "One role definition or one capability bound to one principal in the organization, optionally at a " +
			"scope and in an environment, optionally until a time, optionally conditioned (`where`) and narrowed " +
			"(`except`). Managed through authorization-api's bindings via the control plane, with the credential " +
			"running Terraform: an administrator's token, or an org service principal's own token (a pipeline). " +
			"The door judges the credential's authority the same way for both: it binds only what the credential's " +
			"own bindings hold and may delegate; a refusal (403) is final. A binding cannot be updated, so any change replaces it: the old " +
			"binding is ended before the new one is created, and the principal has no grant in between. " +
			"A create never adopts a binding that already stands (409); import it by binding id.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The binding id (the control-plane physical id).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"target_kind": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString(bindingTargetRole),
				Description:   "What is bound: `role` (set `definition_id`, the default) or `capability` (set `capability`).",
				PlanModifiers: replace,
			},
			"definition_id": schema.StringAttribute{
				Optional:      true,
				Description:   "Id of the role definition to bind (`xema_role.<name>.id`); with `target_kind = \"role\"`.",
				PlanModifiers: replace,
			},
			"capability": schema.StringAttribute{
				Optional:      true,
				Description:   "The capability to bind; with `target_kind = \"capability\"`.",
				PlanModifiers: replace,
			},
			"principal": schema.SingleNestedAttribute{
				Required:      true,
				Description:   "The principal that holds the binding.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplace()},
				Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{
						Required:    true,
						Description: "Kind of principal: `membership`, `team`, `subject` or `principal_set`. A service principal is `kind = \"subject\"` with `ref = \"service:<principalId>\"`.",
					},
					"ref": schema.StringAttribute{
						Required:    true,
						Description: "The principal's id.",
					},
				},
			},
			"scope_ref": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Scope the binding is held at. Unset is the organization root, which reads back here.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"environment_ref": schema.StringAttribute{
				Optional:      true,
				Description:   "Environment the binding is held in; unset for every environment.",
				PlanModifiers: replace,
			},
			"until": schema.StringAttribute{
				Optional:      true,
				Description:   "RFC 3339 date-time after which the binding stops holding; unset for no end.",
				PlanModifiers: replace,
			},
			"where": schema.StringAttribute{
				Optional:   true,
				CustomType: jsontypes.NormalizedType{},
				Description: "A JSON object condition on the binding (write it with `jsonencode`). The door stores it in " +
					"its admitted normal form; the provider keeps what you declared while the door's form is unchanged, " +
					"so the rewrite is never a diff, and shows the door's form (a diff) when it changes out of band.",
				PlanModifiers: replace,
			},
			"where_normalized": schema.StringAttribute{
				Computed:   true,
				CustomType: jsontypes.NormalizedType{},
				Description: "The door's read-back form of `where`, as last observed. The provider compares the door's " +
					"current form against this to tell a rewrite by the door from an out-of-band change.",
			},
			"except": schema.SetAttribute{
				Optional:      true,
				ElementType:   types.StringType,
				Description:   fmt.Sprintf("Actions or entries the binding is narrowed by (at most %d).", maxBindingExcept),
				PlanModifiers: []planmodifier.Set{setplanmodifier.RequiresReplace()},
			},
			"actions": schema.SetAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "The actions the binding resolves to, as the service reports them; null when it reports none.",
			},
			"resolution_state": schema.StringAttribute{
				Computed:    true,
				Description: "The binding's resolution state, as the service reports it (`held_widening` means it exists but is held).",
			},
		},
	}
}

func (r *authorizationBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// ValidateConfig checks what is knowable before any call: the target kind and
// its one target ref, the principal kind, `where` as an object and the
// `except` cap. The door stays the judge of everything else.
func (r *authorizationBindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var targetKind, definitionID, capability, principalKind types.String
	var where jsontypes.Normalized
	var except types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("target_kind"), &targetKind)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("definition_id"), &definitionID)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("capability"), &capability)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("principal").AtName("kind"), &principalKind)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("where"), &where)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("except"), &except)...)
	if resp.Diagnostics.HasError() {
		return
	}

	kind := bindingTargetRole
	if known(targetKind) {
		kind = targetKind.ValueString()
		if !contains(bindingTargetKinds, kind) {
			resp.Diagnostics.AddAttributeError(path.Root("target_kind"), "Invalid target_kind",
				fmt.Sprintf("target_kind must be one of %v, got %q.", bindingTargetKinds, kind))
			return
		}
	} else if targetKind.IsUnknown() {
		return
	}
	named, other, namedValue, otherValue := "definition_id", "capability", definitionID, capability
	if kind == bindingTargetCapability {
		named, other, namedValue, otherValue = "capability", "definition_id", capability, definitionID
	}
	if !otherValue.IsNull() && !otherValue.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root(other), "Conflicting target",
			fmt.Sprintf("target_kind %q takes %s, not %s.", kind, named, other))
	}
	if namedValue.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root(named), "Missing target",
			fmt.Sprintf("target_kind %q requires %s.", kind, named))
	}
	if known(principalKind) && !contains(bindingPrincipals, principalKind.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("principal").AtName("kind"), "Invalid principal kind",
			fmt.Sprintf("principal.kind must be one of %v, got %q.", bindingPrincipals, principalKind.ValueString()))
	}
	if known(where) {
		if _, err := whereObject(where); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("where"), "Invalid where", err.Error())
		}
	}
	if !except.IsNull() && !except.IsUnknown() && len(except.Elements()) > maxBindingExcept {
		resp.Diagnostics.AddAttributeError(path.Root("except"), "Too many except entries",
			fmt.Sprintf("except takes at most %d entries.", maxBindingExcept))
	}
}

func known(v interface {
	IsNull() bool
	IsUnknown() bool
}) bool {
	return !v.IsNull() && !v.IsUnknown()
}

func contains(list []string, v string) bool {
	for _, e := range list {
		if e == v {
			return true
		}
	}
	return false
}

// whereObject parses a declared `where` into the JSON object the door takes.
func whereObject(v jsontypes.Normalized) (map[string]any, error) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(v.ValueString()), &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("where must be a JSON object")
	}
	return obj, nil
}

func (m authorizationBindingModel) toSpec() map[string]any {
	spec := map[string]any{"targetKind": m.TargetKind.ValueString()}
	if v := optString(m.DefinitionID); v != "" {
		spec["definitionId"] = v
	}
	if v := optString(m.Capability); v != "" {
		spec["capability"] = v
	}
	if m.Principal != nil {
		spec["principal"] = map[string]any{
			"kind": m.Principal.Kind.ValueString(),
			"ref":  m.Principal.Ref.ValueString(),
		}
	}
	if v := optString(m.ScopeRef); v != "" {
		spec["scopeRef"] = v
	}
	if v := optString(m.EnvironmentRef); v != "" {
		spec["environmentRef"] = v
	}
	if v := optString(m.Until); v != "" {
		spec["until"] = v
	}
	if known(m.Where) {
		if obj, err := whereObject(m.Where); err == nil {
			spec["where"] = obj
		}
	}
	if known(m.Except) {
		entries := stringElements(m.Except)
		sort.Strings(entries)
		spec["except"] = entries
	}
	return spec
}

func stringElements(s types.Set) []string {
	out := make([]string, 0, len(s.Elements()))
	for _, e := range s.Elements() {
		if str, ok := e.(types.String); ok {
			out = append(out, str.ValueString())
		}
	}
	return out
}

func stringSetOrNull(entries []string) types.Set {
	if len(entries) == 0 {
		return types.SetNull(types.StringType)
	}
	values := make([]attr.Value, len(entries))
	for i, e := range entries {
		values[i] = types.StringValue(e)
	}
	return types.SetValueMust(types.StringType, values)
}

func specStrings(spec map[string]any, key string) []string {
	raw, _ := spec[key].([]any)
	out := make([]string, 0, len(raw))
	for _, e := range raw {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// liveWhere is the door's read-back `where` as normalised JSON, null when the binding has none.
func liveWhere(spec map[string]any) jsontypes.Normalized {
	obj, ok := spec["where"].(map[string]any)
	if !ok {
		return jsontypes.NewNormalizedNull()
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(raw))
}

// sameWhere reports whether two `where` values are the same JSON (a null and a null are the same).
func sameWhere(a, b jsontypes.Normalized) bool {
	if a.IsNull() || b.IsNull() {
		return a.IsNull() == b.IsNull()
	}
	var va, vb any
	if json.Unmarshal([]byte(a.ValueString()), &va) != nil || json.Unmarshal([]byte(b.ValueString()), &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

// applyReadback sets the model from the server's spec and status.
//
// `where`: the door stores the admitted, negation-normal form, not the declared
// text. State keeps two values: `where` (what the user applied) and
// `where_normalized` (the door's form when last observed). A read whose door
// form equals `where_normalized` changed nothing, so `where` stays as declared
// (no diff for the door's rewrite). A read whose door form differs is an
// out-of-band change: `where` takes the door's current form, so the plan shows
// a real diff against the configuration and replaces the binding. On create
// `where_normalized` is still unknown: it takes the first read-back and `where`
// keeps the declared value. An import has both null: a binding that has a
// `where` then differs from null and reads as the door's form.
//
// `until` keeps the declared form when the server's value is the same instant.
func (m *authorizationBindingModel) applyReadback(spec, status map[string]any) {
	m.TargetKind = types.StringValue(specString(spec, "targetKind"))
	m.DefinitionID = strOrNull(specString(spec, "definitionId"))
	m.Capability = strOrNull(specString(spec, "capability"))
	principal, _ := spec["principal"].(map[string]any)
	m.Principal = &authorizationBindingPrincipalModel{
		Kind: types.StringValue(specString(principal, "kind")),
		Ref:  types.StringValue(specString(principal, "ref")),
	}
	m.ScopeRef = types.StringValue(specString(spec, "scopeRef"))
	m.EnvironmentRef = strOrNull(specString(spec, "environmentRef"))

	live := specString(spec, "until")
	if live == "" || !known(m.Until) || !sameInstant(live, m.Until.ValueString()) {
		m.Until = strOrNull(live)
	}

	door := liveWhere(spec)
	if !m.WhereNormalized.IsUnknown() && !sameWhere(m.WhereNormalized, door) {
		m.Where = door
	}
	m.WhereNormalized = door

	entries := specStrings(spec, "except")
	if len(entries) > 0 || !known(m.Except) || len(m.Except.Elements()) > 0 {
		m.Except = stringSetOrNull(entries)
	}

	actions := specStrings(status, "actions")
	m.Actions = stringSetOrNull(actions)
	m.ResolutionState = strOrNull(specString(status, "resolutionState"))
}

// bindingError maps a control-plane refusal to the diagnostic the user acts on.
func bindingError(err error, summary string, target string) (string, string, *path.Path) {
	if e := client.AsAPIError(err, bindingAlreadyExistsCode); e != nil && e.Status == 409 {
		return "Authorization binding already exists", fmt.Sprintf(
			"A live binding with these terms already stands as binding %s. It was not created by this configuration, so it is "+
				"not adopted. Import it with `terraform import xema_authorization_binding.<name> %s`, or end it first.",
			e.BindingID, e.BindingID), nil
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case 403:
			return "The configured credential may not grant this", fmt.Sprintf(
				"The binding was refused (%s): %s. This is final and is not retried. %s", apiErr.Code, apiErr.Text(), forbiddenHint(apiErr.Code)), nil
		case 404:
			if target != "" {
				p := path.Root(target)
				return "Binding target not found", fmt.Sprintf("%s: %s", apiErr.Code, apiErr.Text()), &p
			}
		case 409:
			return "Authorization binding conflict", fmt.Sprintf("%s: %s", apiErr.Code, apiErr.Text()), nil
		}
	}
	return summary, err.Error(), nil
}

func addBindingError(diags *diag.Diagnostics, err error, summary, target string) {
	title, detail, p := bindingError(err, summary, target)
	if p != nil {
		diags.AddAttributeError(*p, title, detail)
		return
	}
	diags.AddError(title, detail)
}

func (r *authorizationBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan authorizationBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	handle, err := r.client.Create(ctx, authorizationBindingKind, plan.toSpec())
	if err != nil {
		target := "definition_id"
		if plan.TargetKind.ValueString() == bindingTargetCapability {
			target = "capability"
		}
		addBindingError(&resp.Diagnostics, err, "Failed to create authorization binding", target)
		return
	}
	plan.ID = types.StringValue(handle.PhysicalID)

	res, err := r.client.Read(ctx, authorizationBindingKind, handle.PhysicalID)
	if err != nil {
		addBindingError(&resp.Diagnostics, err, "Failed to read authorization binding after create", "")
		return
	}
	plan.applyReadback(res.Spec, res.Status)
	r.warnIfHeld(plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *authorizationBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state authorizationBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Read(ctx, authorizationBindingKind, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		addBindingError(&resp.Diagnostics, err, "Failed to read authorization binding", "")
		return
	}
	state.applyReadback(res.Spec, res.Status)
	r.warnIfHeld(state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *authorizationBindingResource) warnIfHeld(m authorizationBindingModel, diags *diag.Diagnostics) {
	if m.ResolutionState.ValueString() == bindingHeldWidening {
		diags.AddWarning("Authorization binding is held",
			fmt.Sprintf("Binding %s exists but is held (%s): it grants nothing until it is released.", m.ID.ValueString(), bindingHeldWidening))
	}
}

// Update is never planned: every attribute requires replacement. It refuses
// rather than write, as the control-plane kind does.
func (r *authorizationBindingResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Authorization bindings are immutable",
		"A binding has no field to change; a different target, principal, scope, environment, end, where or except replaces the resource.")
}

// Delete ends the binding; one that is already gone is done.
func (r *authorizationBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state authorizationBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete(ctx, authorizationBindingKind, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		addBindingError(&resp.Diagnostics, err, "Failed to end authorization binding", "")
	}
}

func (r *authorizationBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// MoveState moves an xema_role_assignment into this resource (a `moved {}`
// block), keeping the binding id: no destroy, no gap. A role assignment is a
// role binding with no capability, where or except.
func (r *authorizationBindingResource) MoveState(ctx context.Context) []resource.StateMover {
	source := &roleAssignmentResource{}
	var sr resource.SchemaResponse
	source.Schema(ctx, resource.SchemaRequest{}, &sr)
	return []resource.StateMover{{
		SourceSchema: &sr.Schema,
		StateMover: func(ctx context.Context, req resource.MoveStateRequest, resp *resource.MoveStateResponse) {
			if req.SourceTypeName != "xema_role_assignment" || req.SourceState == nil {
				return
			}
			var old roleAssignmentModel
			resp.Diagnostics.Append(req.SourceState.Get(ctx, &old)...)
			if resp.Diagnostics.HasError() {
				return
			}
			moved := authorizationBindingModel{
				ID:              old.ID,
				TargetKind:      types.StringValue(bindingTargetRole),
				DefinitionID:    old.DefinitionID,
				Capability:      types.StringNull(),
				ScopeRef:        old.ScopeRef,
				EnvironmentRef:  old.EnvironmentRef,
				Until:           old.Until,
				Where:           jsontypes.NewNormalizedNull(),
				WhereNormalized: jsontypes.NewNormalizedNull(),
				Except:          types.SetNull(types.StringType),
				Actions:         types.SetNull(types.StringType),
				ResolutionState: types.StringNull(),
			}
			if old.Principal != nil {
				moved.Principal = &authorizationBindingPrincipalModel{Kind: old.Principal.Kind, Ref: old.Principal.Ref}
			}
			resp.Diagnostics.Append(resp.TargetState.Set(ctx, &moved)...)
		},
	}}
}

// forbiddenHint names what a 403 asks of the credential: the control plane's
// gate wants the operation held through a role binding; the door's coverage
// wants the credential's own holdings to cover and delegate what it grants.
func forbiddenHint(code string) string {
	switch code {
	case "service-principal-lacks-receiving-operation":
		return "The service principal must hold the named operation through a role binding in the organization."
	case "CONFERRAL_NOT_COVERED":
		return "The credential's own bindings must hold, and may delegate, every operation the binding grants or ends."
	default:
		return "Run Terraform with a credential that has the authority to grant it."
	}
}
