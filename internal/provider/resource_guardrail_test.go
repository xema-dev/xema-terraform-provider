// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// guardrailServer answers as the control-plane guardrail adapter does: the
// physical id is the guardrail id, `applies` reads back sorted and unique, an
// absent scope reads back as the org root, `until` as an ISO string, and an
// update that changes the scope, the effect or `applies` is refused (422), as
// the adapter refuses it.
type guardrailServer struct {
	*httptest.Server
	sent         map[string]any
	updates      []map[string]any
	held         map[string]map[string]any
	refuseStatus int
	refuseBody   map[string]any
	deletes      int
}

func fakeGuardrailControlPlane(t *testing.T) *guardrailServer {
	t.Helper()
	const base = "/control-plane/resources/guardrail"
	fake := &guardrailServer{held: map[string]map[string]any{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, base+"/")
		decode := func() (map[string]any, bool) {
			var body struct {
				Spec map[string]any `json:"spec"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return nil, false
			}
			return body.Spec, true
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == base:
			if fake.refuseStatus != 0 {
				w.WriteHeader(fake.refuseStatus)
				_ = json.NewEncoder(w).Encode(fake.refuseBody)
				return
			}
			spec, ok := decode()
			if !ok {
				return
			}
			fake.sent = spec
			physicalID := "guardrail-" + string(rune('a'+len(fake.held)))
			fake.held[physicalID] = canonicalGuardrail(spec)
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "guardrail", "physicalId": physicalID, "managedKey": nil})
		case r.Method == http.MethodPut && fake.held[id] != nil:
			spec, ok := decode()
			if !ok {
				return
			}
			fake.updates = append(fake.updates, spec)
			next := canonicalGuardrail(spec)
			for _, field := range []string{"scopeRef", "effect", "applies"} {
				if !reflect.DeepEqual(next[field], fake.held[id][field]) {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": "SPEC_FIELD_IMMUTABLE", "message": field + " cannot change in place"})
					return
				}
			}
			fake.held[id] = next
			writeData(w, map[string]any{"kind": "guardrail", "physicalId": id, "managedKey": nil, "spec": next})
		case r.Method == http.MethodDelete:
			fake.deletes++
			if fake.held[id] == nil {
				http.NotFound(w, r)
				return
			}
			delete(fake.held, id)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && fake.held[id] != nil:
			writeData(w, map[string]any{"kind": "guardrail", "physicalId": id, "managedKey": nil, "spec": fake.held[id]})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

// canonicalGuardrail is the spec the adapter reads back for a declared one.
func canonicalGuardrail(spec map[string]any) map[string]any {
	out := map[string]any{"scopeRef": "org-root", "effect": spec["effect"]}
	if v, ok := spec["scopeRef"]; ok {
		out["scopeRef"] = v
	}
	applies, _ := spec["applies"].(map[string]any)
	canonical := map[string]any{}
	for k, v := range applies {
		canonical[k] = v
	}
	if actions, ok := applies["actions"].([]any); ok {
		set := map[string]bool{}
		var sorted []string
		for _, a := range actions {
			if s, _ := a.(string); !set[s] {
				set[s] = true
				sorted = append(sorted, s)
			}
		}
		sort.Strings(sorted)
		list := make([]any, len(sorted))
		for i, s := range sorted {
			list[i] = s
		}
		canonical["actions"] = list
	}
	out["applies"] = canonical
	if v, ok := spec["parameters"]; ok {
		out["parameters"] = v
	}
	if until, ok := spec["until"].(string); ok {
		out["until"] = strings.Replace(until, "Z", ".000Z", 1)
	}
	return out
}

func guardrailSchema(t *testing.T, r *guardrailResource) (schema.Schema, tftypes.Object) {
	t.Helper()
	ctx := context.Background()
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	if sr.Diagnostics.HasError() {
		t.Fatalf("schema: %v", sr.Diagnostics)
	}
	return sr.Schema, sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
}

func newGuardrailResource(fake *guardrailServer) *guardrailResource {
	return &guardrailResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
}

func principalSet(entries ...[2]string) types.Set {
	if len(entries) == 0 {
		return types.SetNull(guardrailPrincipalType)
	}
	values := make([]attr.Value, len(entries))
	for i, e := range entries {
		values[i] = types.ObjectValueMust(guardrailPrincipalAttrTypes, map[string]attr.Value{
			"kind": types.StringValue(e[0]), "ref": types.StringValue(e[1]),
		})
	}
	return types.SetValueMust(guardrailPrincipalType, values)
}

// capPlan is the plan of a boundary: effect cap over the given actions, scope unset.
func capPlan(until string, actions ...string) guardrailModel {
	return guardrailModel{
		ID:       types.StringUnknown(),
		ScopeRef: types.StringUnknown(),
		Effect:   types.StringValue("cap"),
		Applies: &guardrailAppliesModel{
			Actions:        stringSetOrNull(actions),
			Principals:     principalSet([2]string{"team", "t-guests"}, [2]string{"membership", "m-1"}),
			SubjectKind:    types.StringValue("guest"),
			EnvironmentRef: types.StringNull(),
		},
		Parameters: jsontypes.NewNormalizedNull(),
		Until:      strOrNull(until),
	}
}

func createGuardrail(t *testing.T, fake *guardrailServer, plan guardrailModel) (*guardrailResource, resource.CreateResponse) {
	t.Helper()
	ctx := context.Background()
	r := newGuardrailResource(fake)
	sch, obj := guardrailSchema(t, r)
	p := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: p}, &resp)
	return r, resp
}

func mustCreateGuardrail(t *testing.T, fake *guardrailServer, plan guardrailModel) (*guardrailResource, resource.CreateResponse) {
	t.Helper()
	r, resp := createGuardrail(t, fake, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	return r, resp
}

func readGuardrail(t *testing.T, r *guardrailResource, state tfsdk.State) (resource.ReadResponse, guardrailModel) {
	t.Helper()
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var got guardrailModel
	if !resp.State.Raw.IsNull() {
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
	}
	return resp, got
}

func TestGuardrailCapIsWrittenAsTheAdapterExpectsAndReadsBack(t *testing.T) {
	fake := fakeGuardrailControlPlane(t)
	_, resp := mustCreateGuardrail(t, fake, capPlan("2099-01-01T00:00:00Z", "project.delete", "billing.*", "agent.run"))

	if fake.sent["effect"] != "cap" {
		t.Errorf("effect = %#v", fake.sent["effect"])
	}
	for _, absent := range []string{"scopeRef", "parameters", "org", "orgId", "setBy", "boundary"} {
		if _, ok := fake.sent[absent]; ok {
			t.Errorf("%s must not be sent: %#v", absent, fake.sent)
		}
	}
	applies, _ := fake.sent["applies"].(map[string]any)
	if got, want := applies["actions"], []any{"agent.run", "billing.*", "project.delete"}; !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %#v, want %#v", got, want)
	}
	principals, _ := applies["principals"].([]any)
	if len(principals) != 2 || principals[0].(map[string]any)["kind"] != "membership" || principals[1].(map[string]any)["ref"] != "t-guests" {
		t.Errorf("principals = %#v", applies["principals"])
	}
	if applies["subjectKind"] != "guest" {
		t.Errorf("subjectKind = %#v", applies["subjectKind"])
	}
	if _, ok := applies["environmentRef"]; ok {
		t.Errorf("environmentRef must not be sent: %#v", applies)
	}

	var got guardrailModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "guardrail-a" || got.ScopeRef.ValueString() != "org-root" || got.Effect.ValueString() != "cap" ||
		got.Until.ValueString() != "2099-01-01T00:00:00Z" || !got.Parameters.IsNull() || got.Applies == nil ||
		got.Applies.SubjectKind.ValueString() != "guest" || len(got.Applies.Actions.Elements()) != 3 {
		t.Errorf("unexpected state: %#v", got)
	}
}

func TestGuardrailReadBackIsNoDrift(t *testing.T) {
	fake := fakeGuardrailControlPlane(t)
	plan := capPlan("2099-01-01T00:00:00Z", "z.last", "a.first")
	plan.Parameters = jsontypes.NewNormalizedValue(`{ "limit": 3,  "kind": "ceiling" }`)
	r, createResp := mustCreateGuardrail(t, fake, plan)
	before := createResp.State.Raw.Copy()
	resp, _ := readGuardrail(t, r, createResp.State)
	if !resp.State.Raw.Equal(before) {
		t.Errorf("a read-back of an unchanged guardrail must not change state:\n%v\n%v", before, resp.State.Raw)
	}
}

func TestGuardrailOutOfBandChangeIsDetected(t *testing.T) {
	fake := fakeGuardrailControlPlane(t)
	r, createResp := mustCreateGuardrail(t, fake, capPlan("", "project.delete"))
	fake.held["guardrail-a"]["effect"] = "deny"
	fake.held["guardrail-a"]["applies"] = map[string]any{"actions": []any{"project.delete", "project.create"}}
	_, got := readGuardrail(t, r, createResp.State)
	if got.Effect.ValueString() != "deny" || len(got.Applies.Actions.Elements()) != 2 || !got.Applies.Principals.IsNull() {
		t.Errorf("the door's current form must show as a diff: %#v", got)
	}
}

func TestGuardrailGoneReadsAsRemoved(t *testing.T) {
	fake := fakeGuardrailControlPlane(t)
	r, createResp := mustCreateGuardrail(t, fake, capPlan("", "project.delete"))
	fake.held = map[string]map[string]any{}
	resp, _ := readGuardrail(t, r, createResp.State)
	if !resp.State.Raw.IsNull() {
		t.Error("a guardrail that is gone must leave state")
	}
}

func TestGuardrailUpdatesParametersAndUntilInPlace(t *testing.T) {
	ctx := context.Background()
	fake := fakeGuardrailControlPlane(t)
	r, createResp := mustCreateGuardrail(t, fake, capPlan("2099-01-01T00:00:00Z", "project.delete"))
	var state guardrailModel
	if diags := createResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}

	plan := state
	plan.Parameters = jsontypes.NewNormalizedValue(`{"limit":5}`)
	plan.Until = types.StringValue("2100-01-01T00:00:00Z")
	sch, obj := guardrailSchema(t, r)
	p := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	resp := resource.UpdateResponse{State: createResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: p, State: createResp.State}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if len(fake.updates) != 1 || fake.updates[0]["until"] != "2100-01-01T00:00:00Z" ||
		!reflect.DeepEqual(fake.updates[0]["parameters"], map[string]any{"limit": float64(5)}) || fake.updates[0]["effect"] != "cap" {
		t.Errorf("updates = %#v", fake.updates)
	}
	var got guardrailModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "guardrail-a" || got.Until.ValueString() != "2100-01-01T00:00:00Z" || got.Parameters.IsNull() {
		t.Errorf("unexpected state: %#v", got)
	}

	// Removing the end sends none; the adapter reads that as no end.
	plan.Until = types.StringNull()
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	resp = resource.UpdateResponse{State: resp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: p, State: resp.State}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if _, ok := fake.updates[1]["until"]; ok {
		t.Errorf("a removed until is not sent: %#v", fake.updates[1])
	}
	if diags := resp.State.Get(ctx, &got); diags.HasError() || !got.Until.IsNull() {
		t.Errorf("until must read back as no end: %v %#v", diags, got)
	}
}

func TestGuardrailDeleteIsIdempotent(t *testing.T) {
	fake := fakeGuardrailControlPlane(t)
	r, createResp := mustCreateGuardrail(t, fake, capPlan("", "project.delete"))
	for i := 0; i < 2; i++ {
		delResp := resource.DeleteResponse{State: createResp.State}
		r.Delete(context.Background(), resource.DeleteRequest{State: createResp.State}, &delResp)
		if delResp.Diagnostics.HasError() {
			t.Fatalf("delete %d: %v", i, delResp.Diagnostics)
		}
	}
	if fake.deletes != 2 || len(fake.held) != 0 {
		t.Errorf("deletes = %d, held = %#v", fake.deletes, fake.held)
	}
}

func TestGuardrailRefusedByTheDoorIsFinal(t *testing.T) {
	fake := fakeGuardrailControlPlane(t)
	fake.refuseStatus = http.StatusForbidden
	fake.refuseBody = map[string]any{"code": "GUARDRAIL_AUTHORITY_NOT_ADMITTED", "message": "not an administrator"}
	_, resp := createGuardrail(t, fake, capPlan("", "project.delete"))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a 403 must fail the create")
	}
	e := resp.Diagnostics.Errors()[0]
	if !strings.Contains(e.Summary(), "may not set this guardrail") || !strings.Contains(e.Detail(), "GUARDRAIL_AUTHORITY_NOT_ADMITTED") {
		t.Errorf("diagnostic = %q / %q", e.Summary(), e.Detail())
	}
	if len(fake.held) != 0 {
		t.Error("nothing is written")
	}
}

func TestGuardrailImportReadsTheServer(t *testing.T) {
	fake := fakeGuardrailControlPlane(t)
	fake.held["guardrail-x"] = map[string]any{
		"scopeRef":   "org-root",
		"effect":     "cap",
		"applies":    map[string]any{"actions": []any{"a.b"}, "environmentRef": "env-prod"},
		"parameters": map[string]any{"limit": 1},
	}
	ctx := context.Background()
	r := newGuardrailResource(fake)
	sch, obj := guardrailSchema(t, r)
	importResp := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "guardrail-x"}, &importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("import: %v", importResp.Diagnostics)
	}
	_, got := readGuardrail(t, r, importResp.State)
	if got.Effect.ValueString() != "cap" || got.Applies.EnvironmentRef.ValueString() != "env-prod" ||
		!got.Applies.Principals.IsNull() || !got.Applies.SubjectKind.IsNull() ||
		!sameWhere(got.Parameters, jsontypes.NewNormalizedValue(`{"limit":1}`)) {
		t.Errorf("unexpected state: %#v", got)
	}
}

// A scope, an effect or an `applies` change is a replacement: the adapter
// refuses it in place, so each plans one.
func TestGuardrailSchemaReplacesOnScopeEffectAndApplies(t *testing.T) {
	sch, _ := guardrailSchema(t, &guardrailResource{})
	for _, name := range []string{"scope_ref", "effect"} {
		a, ok := sch.Attributes[name].(schema.StringAttribute)
		if !ok || len(a.PlanModifiers) == 0 {
			t.Errorf("%s must replace the resource", name)
		}
	}
	if applies, ok := sch.Attributes["applies"].(schema.SingleNestedAttribute); !ok || !applies.IsRequired() || len(applies.PlanModifiers) == 0 {
		t.Error("applies must be required and replace the resource")
	}
	for _, name := range []string{"until", "parameters"} {
		if !sch.Attributes[name].IsOptional() {
			t.Errorf("%s must be optional", name)
		}
	}
	if until := sch.Attributes["until"].(schema.StringAttribute); len(until.PlanModifiers) != 0 {
		t.Error("until changes in place")
	}
	if id := sch.Attributes["id"]; !id.IsComputed() || id.IsOptional() {
		t.Error("id must be Computed and not Optional")
	}
	for _, name := range []string{"org", "org_id", "set_by", "boundary"} {
		if _, ok := sch.Attributes[name]; ok {
			t.Errorf("%s must not exist: the org is the credential's and a boundary is effect = cap", name)
		}
	}
}

func TestGuardrailRemovingParametersReplaces(t *testing.T) {
	cases := []struct {
		name          string
		config, state types.String
		want          bool
	}{
		{"removed", types.StringNull(), types.StringValue(`{"a":1}`), true},
		{"changed", types.StringValue(`{"a":2}`), types.StringValue(`{"a":1}`), false},
		{"added", types.StringValue(`{"a":1}`), types.StringNull(), false},
		{"absent", types.StringNull(), types.StringNull(), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := &stringplanmodifier.RequiresReplaceIfFuncResponse{}
			guardrailParametersRemoved(context.Background(), planmodifier.StringRequest{ConfigValue: c.config, StateValue: c.state}, resp)
			if resp.RequiresReplace != c.want {
				t.Errorf("RequiresReplace = %v, want %v", resp.RequiresReplace, c.want)
			}
		})
	}
}

func TestGuardrailValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &guardrailResource{}
	sch, obj := guardrailSchema(t, r)
	appliesType := obj.AttributeTypes["applies"].(tftypes.Object)
	principalType := appliesType.AttributeTypes["principals"].(tftypes.Set).ElementType
	str := func(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	actionSet := func(actions ...string) tftypes.Value {
		values := make([]tftypes.Value, len(actions))
		for i, a := range actions {
			values[i] = str(a)
		}
		return tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, values)
	}
	principals := func(kind string) tftypes.Value {
		return tftypes.NewValue(tftypes.Set{ElementType: principalType}, []tftypes.Value{
			tftypes.NewValue(principalType, map[string]tftypes.Value{"kind": str(kind), "ref": str("r1")}),
		})
	}
	nullSet := func(typ tftypes.Type) tftypes.Value { return tftypes.NewValue(tftypes.Set{ElementType: typ}, nil) }

	cases := []struct {
		name        string
		effect      any
		actions     tftypes.Value
		principals  tftypes.Value
		subjectKind any
		parameters  any
		wantErr     bool
	}{
		{"cap", "cap", actionSet("a.b"), nullSet(principalType), nil, nil, false},
		{"effect is closed", "boundary", actionSet("a.b"), nullSet(principalType), nil, nil, true},
		{"no actions", "cap", actionSet(), nullSet(principalType), nil, nil, true},
		{"principal kind is closed", "cap", actionSet("a.b"), principals("service"), nil, nil, true},
		{"principal kind team", "cap", actionSet("a.b"), principals("team"), nil, nil, false},
		{"subject kind is closed", "cap", actionSet("a.b"), nullSet(principalType), "robot", nil, true},
		{"subject kind guest", "cap", actionSet("a.b"), nullSet(principalType), "guest", nil, false},
		{"parameters must be an object", "cap", actionSet("a.b"), nullSet(principalType), nil, `[1]`, true},
		{"parameters object", "cap", actionSet("a.b"), nullSet(principalType), nil, `{"a":1}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			attrs := map[string]tftypes.Value{}
			for name, typ := range obj.AttributeTypes {
				attrs[name] = tftypes.NewValue(typ, nil)
			}
			attrs["effect"] = str(c.effect)
			attrs["parameters"] = str(c.parameters)
			attrs["applies"] = tftypes.NewValue(appliesType, map[string]tftypes.Value{
				"actions":         c.actions,
				"principals":      c.principals,
				"subject_kind":    str(c.subjectKind),
				"environment_ref": str(nil),
			})
			resp := resource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(obj, attrs)}}, &resp)
			if resp.Diagnostics.HasError() != c.wantErr {
				t.Errorf("errors = %v, want error %v", resp.Diagnostics, c.wantErr)
			}
		})
	}
}
