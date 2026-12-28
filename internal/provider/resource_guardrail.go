// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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

// guardrailKind is the XemaResourceKind wire value for guardrails.
const guardrailKind = "guardrail"

const (
	// guardrailEffectCap is the effect that makes a guardrail a boundary: it caps what roles confer.
	guardrailEffectCap = "cap"
	// maxGuardrailActions and maxGuardrailPrincipals are the door's caps on `applies`.
	maxGuardrailActions    = 64
	maxGuardrailPrincipals = 64
)

var (
	// guardrailEffects is the closed set of effects the door admits.
	guardrailEffects = []string{"deny", "ask", guardrailEffectCap, "require"}
	// guardrailSubjectKinds is the closed set of subject kinds `applies` may narrow to.
	guardrailSubjectKinds = []string{"agent", "guest", "workload", "person"}
	// guardrailPrincipalKinds is the closed set of principal kinds `applies` may name.
	guardrailPrincipalKinds = []string{"membership", "team", "subject"}

	guardrailPrincipalAttrTypes = map[string]attr.Type{"kind": types.StringType, "ref": types.StringType}
	guardrailPrincipalType      = types.ObjectType{AttrTypes: guardrailPrincipalAttrTypes}
)

var (
	_ resource.Resource                   = (*guardrailResource)(nil)
	_ resource.ResourceWithConfigure      = (*guardrailResource)(nil)
	_ resource.ResourceWithImportState    = (*guardrailResource)(nil)
	_ resource.ResourceWithValidateConfig = (*guardrailResource)(nil)
)

type guardrailResource struct {
	client *client.Client
}

// NewGuardrailResource is the factory registered with the provider.
func NewGuardrailResource() resource.Resource {
	return &guardrailResource{}
}

// guardrailAppliesModel mirrors the `applies` the door admits: the actions
// (globs) a guardrail names, narrowed by who and where.
type guardrailAppliesModel struct {
	Actions        types.Set    `tfsdk:"actions"`
	Principals     types.Set    `tfsdk:"principals"`
	SubjectKind    types.String `tfsdk:"subject_kind"`
	EnvironmentRef types.String `tfsdk:"environment_ref"`
}

// guardrailModel mirrors the guardrail kind spec. The control-plane adapter
// updates only `parameters` and `until` in place; another scope, effect or
// `applies` replaces the guardrail.
type guardrailModel struct {
	ID         types.String           `tfsdk:"id"`
	ScopeRef   types.String           `tfsdk:"scope_ref"`
	Effect     types.String           `tfsdk:"effect"`
	Applies    *guardrailAppliesModel `tfsdk:"applies"`
	Parameters jsontypes.Normalized   `tfsdk:"parameters"`
	Until      types.String           `tfsdk:"until"`
}

func (r *guardrailResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_guardrail"
}

// guardrailParametersRemoved plans a replacement when `parameters` is removed:
// the adapter cannot remove them in place.
func guardrailParametersRemoved(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = req.ConfigValue.IsNull() && !req.StateValue.IsNull()
}

func (r *guardrailResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A guardrail narrows the authority roles confer in the organization: `effect = \"cap\"` is a " +
			"boundary (a ceiling no role or binding exceeds), `deny` refuses, `ask` asks for approval and `require` " +
			"demands a requirement. Managed through authorization-api's guardrails via the control plane, with the " +
			"credential running Terraform: the door judges that credential and a refusal (403) is final. Only " +
			"`parameters` and `until` change in place; another `scope_ref`, `effect` or `applies` replaces the " +
			"guardrail (the old one is ended and a new one written under a new id). Only guardrails the organization " +
			"set are managed here; one a deployment or an installation set is not adopted.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The guardrail id (the control-plane physical id).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"scope_ref": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Space ref the guardrail binds at (`xema://orgs/<org>` or `xema://orgs/<org>/projects/<project>`). " +
					"Unset is the organization root, which reads back here. A change replaces the guardrail.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"effect": schema.StringAttribute{
				Required: true,
				Description: fmt.Sprintf("What the guardrail does: one of %v. `cap` makes it a boundary. A change replaces the guardrail.",
					guardrailEffects),
				PlanModifiers: replace,
			},
			"applies": schema.SingleNestedAttribute{
				Required:      true,
				Description:   "What the guardrail applies to. A change replaces the guardrail.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplace()},
				Attributes: map[string]schema.Attribute{
					"actions": schema.SetAttribute{
						Required:    true,
						ElementType: types.StringType,
						Description: fmt.Sprintf("The actions (globs) it applies to; between 1 and %d. The door keeps them sorted and unique.", maxGuardrailActions),
					},
					"principals": schema.SetNestedAttribute{
						Optional:    true,
						Description: fmt.Sprintf("Named principals it applies to (at most %d); unset is every principal.", maxGuardrailPrincipals),
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"kind": schema.StringAttribute{
									Required:    true,
									Description: fmt.Sprintf("Kind of principal: one of %v.", guardrailPrincipalKinds),
								},
								"ref": schema.StringAttribute{
									Required:    true,
									Description: "The principal's ref (a membership id, a team id or `<subjectKind>:<id>`).",
								},
							},
						},
					},
					"subject_kind": schema.StringAttribute{
						Optional:    true,
						Description: fmt.Sprintf("Narrows it to one kind of subject: one of %v; unset is every kind.", guardrailSubjectKinds),
					},
					"environment_ref": schema.StringAttribute{
						Optional:    true,
						Description: "Narrows it to one environment; unset is every environment.",
					},
				},
			},
			"parameters": schema.StringAttribute{
				Optional:   true,
				CustomType: jsontypes.NormalizedType{},
				Description: "A JSON object of parameters for the effect (write it with `jsonencode`). Changes in place; " +
					"removing it replaces the guardrail, because the door cannot remove parameters in place.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(guardrailParametersRemoved,
						"Removing parameters replaces the guardrail.", "Removing parameters replaces the guardrail."),
				},
			},
			"until": schema.StringAttribute{
				Optional:    true,
				Description: "RFC 3339 date-time after which the guardrail stops binding; unset for no end. Changes in place.",
			},
		},
	}
}

func (r *guardrailResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, orgScoped, &resp.Diagnostics)
}

// ValidateConfig checks what is knowable before any call: the closed sets
// (effect, subject kind, principal kind), the bounds on `applies` and
// `parameters` as an object. The door stays the judge of everything else.
func (r *guardrailResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var effect, subjectKind types.String
	var actions, principals types.Set
	var parameters jsontypes.Normalized
	appliesPath := path.Root("applies")
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("effect"), &effect)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("parameters"), &parameters)...)
	var applies types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, appliesPath, &applies)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if known(applies) {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, appliesPath.AtName("actions"), &actions)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, appliesPath.AtName("principals"), &principals)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, appliesPath.AtName("subject_kind"), &subjectKind)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if known(effect) && !contains(guardrailEffects, effect.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("effect"), "Invalid effect",
			fmt.Sprintf("effect must be one of %v, got %q.", guardrailEffects, effect.ValueString()))
	}
	if known(parameters) {
		if _, err := whereObject(parameters); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("parameters"), "Invalid parameters", "parameters must be a JSON object")
		}
	}
	if known(subjectKind) && !contains(guardrailSubjectKinds, subjectKind.ValueString()) {
		resp.Diagnostics.AddAttributeError(appliesPath.AtName("subject_kind"), "Invalid subject kind",
			fmt.Sprintf("applies.subject_kind must be one of %v, got %q.", guardrailSubjectKinds, subjectKind.ValueString()))
	}
	if known(actions) {
		n := len(actions.Elements())
		if n < 1 || n > maxGuardrailActions {
			resp.Diagnostics.AddAttributeError(appliesPath.AtName("actions"), "Invalid actions",
				fmt.Sprintf("applies.actions takes between 1 and %d actions, got %d.", maxGuardrailActions, n))
		}
	}
	if known(principals) {
		elements := principals.Elements()
		if len(elements) > maxGuardrailPrincipals {
			resp.Diagnostics.AddAttributeError(appliesPath.AtName("principals"), "Too many principals",
				fmt.Sprintf("applies.principals takes at most %d entries.", maxGuardrailPrincipals))
		}
		for _, e := range elements {
			o, ok := e.(types.Object)
			if !ok || !known(o) {
				continue
			}
			if kind, ok := o.Attributes()["kind"].(types.String); ok && known(kind) && !contains(guardrailPrincipalKinds, kind.ValueString()) {
				resp.Diagnostics.AddAttributeError(appliesPath.AtName("principals"), "Invalid principal kind",
					fmt.Sprintf("applies.principals[].kind must be one of %v, got %q.", guardrailPrincipalKinds, kind.ValueString()))
			}
		}
	}
}

// principalEntries reads the declared principals as kind/ref pairs, sorted for a stable wire form.
func (a guardrailAppliesModel) principalEntries() []map[string]any {
	var out []map[string]any
	for _, e := range a.Principals.Elements() {
		o, ok := e.(types.Object)
		if !ok {
			continue
		}
		kind, _ := o.Attributes()["kind"].(types.String)
		ref, _ := o.Attributes()["ref"].(types.String)
		out = append(out, map[string]any{"kind": kind.ValueString(), "ref": ref.ValueString()})
	}
	sort.Slice(out, func(i, j int) bool {
		ki, kj := out[i]["kind"].(string), out[j]["kind"].(string)
		if ki != kj {
			return ki < kj
		}
		return out[i]["ref"].(string) < out[j]["ref"].(string)
	})
	return out
}

func (m guardrailModel) toSpec() map[string]any {
	spec := map[string]any{"effect": m.Effect.ValueString()}
	if m.Applies != nil {
		actions := stringElements(m.Applies.Actions)
		sort.Strings(actions)
		applies := map[string]any{"actions": actions}
		if principals := m.Applies.principalEntries(); len(principals) > 0 {
			applies["principals"] = principals
		}
		if v := optString(m.Applies.SubjectKind); v != "" {
			applies["subjectKind"] = v
		}
		if v := optString(m.Applies.EnvironmentRef); v != "" {
			applies["environmentRef"] = v
		}
		spec["applies"] = applies
	}
	if v := optString(m.ScopeRef); v != "" {
		spec["scopeRef"] = v
	}
	if known(m.Parameters) {
		if obj, err := whereObject(m.Parameters); err == nil {
			spec["parameters"] = obj
		}
	}
	if v := optString(m.Until); v != "" {
		spec["until"] = v
	}
	return spec
}

// liveJSONObject is a read-back JSON object field as normalised JSON, null when the spec has none.
func liveJSONObject(spec map[string]any, key string) jsontypes.Normalized {
	obj, ok := spec[key].(map[string]any)
	if !ok {
		return jsontypes.NewNormalizedNull()
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(raw))
}

// applyReadback sets the model from the server's spec, in the canonical form
// the adapter reads back: the scope always stated, `applies` sorted and unique,
// null parameters and a null `until` absent.
//
// `parameters` and `until` keep the declared form while the server's value is
// the same JSON or the same instant, so a rewrite is never a diff; any other
// server value (an out-of-band change) takes the server's form and so shows as
// a diff against the configuration.
func (m *guardrailModel) applyReadback(spec map[string]any) {
	m.ScopeRef = types.StringValue(specString(spec, "scopeRef"))
	m.Effect = types.StringValue(specString(spec, "effect"))

	applies, _ := spec["applies"].(map[string]any)
	read := &guardrailAppliesModel{
		Actions:        stringSetOrNull(specStrings(applies, "actions")),
		Principals:     types.SetNull(guardrailPrincipalType),
		SubjectKind:    strOrNull(specString(applies, "subjectKind")),
		EnvironmentRef: strOrNull(specString(applies, "environmentRef")),
	}
	var principals []attr.Value
	rawPrincipals, _ := applies["principals"].([]any)
	for _, p := range rawPrincipals {
		pm, _ := p.(map[string]any)
		principals = append(principals, types.ObjectValueMust(guardrailPrincipalAttrTypes, map[string]attr.Value{
			"kind": types.StringValue(specString(pm, "kind")),
			"ref":  types.StringValue(specString(pm, "ref")),
		}))
	}
	if len(principals) > 0 {
		read.Principals = types.SetValueMust(guardrailPrincipalType, principals)
	}
	m.Applies = read

	door := liveJSONObject(spec, "parameters")
	if !known(m.Parameters) || !sameWhere(m.Parameters, door) {
		m.Parameters = door
	}

	live := specString(spec, "until")
	if live == "" || !known(m.Until) || !sameInstant(live, m.Until.ValueString()) {
		m.Until = strOrNull(live)
	}
}

// guardrailError maps a control-plane refusal to the diagnostic the user acts on.
func guardrailError(err error, summary string) (string, string) {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case 403:
			return "The configured credential may not set this guardrail", fmt.Sprintf(
				"The door refused the guardrail (%s): %s. This is final and is not retried; a credential with the authority "+
					"to set it must run Terraform.", apiErr.Code, apiErr.Text())
		case 422:
			return "The guardrail was refused", fmt.Sprintf("%s: %s", apiErr.Code, apiErr.Text())
		}
	}
	return summary, err.Error()
}

func addGuardrailError(diags *diag.Diagnostics, err error, summary string) {
	title, detail := guardrailError(err, summary)
	diags.AddError(title, detail)
}

func (r *guardrailResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan guardrailModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	handle, err := r.client.Create(ctx, guardrailKind, plan.toSpec())
	if err != nil {
		addGuardrailError(&resp.Diagnostics, err, "Failed to create guardrail")
		return
	}
	warnRefusal(&resp.Diagnostics, handle.Refusal)
	saveCreated(ctx, req.Plan, &resp.State, handle.PhysicalID, &resp.Diagnostics)
	plan.ID = types.StringValue(handle.PhysicalID)

	res, err := r.client.Read(ctx, guardrailKind, handle.PhysicalID)
	if err != nil {
		addGuardrailError(&resp.Diagnostics, err, "Failed to read guardrail after create")
		return
	}
	plan.applyReadback(res.Spec)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *guardrailResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state guardrailModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	res, err := r.client.Read(ctx, guardrailKind, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		addGuardrailError(&resp.Diagnostics, err, "Failed to read guardrail")
		return
	}
	state.applyReadback(res.Spec)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes `parameters` and `until`, the only fields the adapter updates
// in place. A scope, effect or `applies` change is planned as a replacement and
// never reaches here.
func (r *guardrailResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state guardrailModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID

	updated, err := r.client.Update(ctx, guardrailKind, state.ID.ValueString(), plan.toSpec())
	if err != nil {
		addGuardrailError(&resp.Diagnostics, err, "Failed to update guardrail")
		return
	}
	warnRefusal(&resp.Diagnostics, updated.Refusal)
	res, err := r.client.Read(ctx, guardrailKind, state.ID.ValueString())
	if err != nil {
		addGuardrailError(&resp.Diagnostics, err, "Failed to read guardrail after update")
		return
	}
	plan.applyReadback(res.Spec)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete ends the guardrail; one that is already gone is done.
func (r *guardrailResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state guardrailModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete(ctx, guardrailKind, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		addGuardrailError(&resp.Diagnostics, err, "Failed to end guardrail")
	}
}

func (r *guardrailResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
