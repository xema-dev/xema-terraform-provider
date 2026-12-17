// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// doorWhere is the form the fake door stores for any declared `where`: the
// admitted, negation-normal form, not the declared text.
const doorWhere = `{"not":{"attr":"env","eq":"prod"}}`

type bindingServer struct {
	*httptest.Server
	sent map[string]any
	// held is the bindings the server holds, by physical id.
	held map[string]map[string]any
	// status is the observed state reported beside the spec, by physical id.
	status map[string]map[string]any
	// refuse answers a create with this status and body instead of writing.
	refuseStatus int
	refuseBody   map[string]any
	deletes      int
	// offered is the role names a biome installed in the org offers; resolvable answers 422 for any other.
	offered map[string]bool
	// resolvableChecks is the specs the resolvable check was asked about.
	resolvableChecks []map[string]any
}

// fakeBindingControlPlane answers as the authorization-binding kind does: the
// physical id is the binding id, `where` reads back in the door's form, an
// absent binding reads 404, and so does deleting one that is gone.
func fakeBindingControlPlane(t *testing.T) *bindingServer {
	t.Helper()
	const base = "/control-plane/resources/authorization-binding"
	fake := &bindingServer{held: map[string]map[string]any{}, status: map[string]map[string]any{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, base+"/")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == base+"/resolvable":
			var body struct {
				Spec map[string]any `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fake.resolvableChecks = append(fake.resolvableChecks, body.Spec)
			name, _ := body.Spec["roleName"].(string)
			if name == "" || fake.offered[name] {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			domain, role, _ := strings.Cut(name, ":")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": "ROLE_NAME_UNRESOLVED",
				"message": "Role \"" + role + "\" of biome \"" + domain + "\" (" + name + ") is not offered in organization org-1: " +
					"no biome installed in it declares that role. Install the biome, or name a role it declares.",
				"roleName": name, "biome": domain, "role": role,
			})
		case r.Method == http.MethodPost && r.URL.Path == base:
			if fake.refuseStatus != 0 {
				w.WriteHeader(fake.refuseStatus)
				_ = json.NewEncoder(w).Encode(fake.refuseBody)
				return
			}
			var body struct {
				Spec map[string]any `json:"spec"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			fake.sent = body.Spec
			physicalID := "binding-" + body.Spec["principal"].(map[string]any)["ref"].(string)
			held := map[string]any{}
			for k, v := range body.Spec {
				held[k] = v
			}
			held["scopeRef"] = "org-root"
			if _, ok := held["where"]; ok {
				var rewritten map[string]any
				_ = json.Unmarshal([]byte(doorWhere), &rewritten)
				held["where"] = rewritten
			}
			if until, ok := held["until"].(string); ok {
				held["until"] = strings.Replace(until, "Z", ".000Z", 1)
			}
			fake.held[physicalID] = held
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "authorization-binding", "physicalId": physicalID, "managedKey": physicalID})
		case r.Method == http.MethodDelete:
			fake.deletes++
			if fake.held[id] == nil {
				http.NotFound(w, r)
				return
			}
			delete(fake.held, id)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && fake.held[id] != nil:
			out := map[string]any{"kind": "authorization-binding", "physicalId": id, "managedKey": id, "spec": fake.held[id]}
			if st := fake.status[id]; st != nil {
				out["status"] = st
			}
			writeData(w, out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func bindingSchema(t *testing.T, r *authorizationBindingResource) (schema.Schema, tftypes.Object) {
	t.Helper()
	ctx := context.Background()
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	return sr.Schema, sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
}

// bindingPlan is the plan of a role binding for principalRef; where is the declared JSON ("" for none).
func bindingPlan(principalRef, where, until string) authorizationBindingModel {
	m := authorizationBindingModel{
		ID:              types.StringUnknown(),
		TargetKind:      types.StringValue("role"),
		DefinitionID:    types.StringValue("ckrole1"),
		Capability:      types.StringNull(),
		RoleName:        types.StringNull(),
		Principal:       &authorizationBindingPrincipalModel{Kind: types.StringValue("team"), Ref: newPrincipalRef(principalRef)},
		ScopeRef:        types.StringUnknown(),
		EnvironmentRef:  types.StringNull(),
		Until:           strOrNull(until),
		Where:           jsontypes.NewNormalizedNull(),
		WhereNormalized: jsontypes.NewNormalizedUnknown(),
		Except:          types.SetNull(types.StringType),
		Actions:         types.SetUnknown(types.StringType),
		ResolutionState: types.StringUnknown(),
	}
	if where != "" {
		m.Where = jsontypes.NewNormalizedValue(where)
	}
	return m
}

func newBindingResource(fake *bindingServer) *authorizationBindingResource {
	return &authorizationBindingResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
}

func createBinding(t *testing.T, fake *bindingServer, plan authorizationBindingModel) (*authorizationBindingResource, resource.CreateResponse) {
	t.Helper()
	ctx := context.Background()
	r := newBindingResource(fake)
	sch, obj := bindingSchema(t, r)
	p := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: p}, &resp)
	return r, resp
}

func mustCreateBinding(t *testing.T, fake *bindingServer, plan authorizationBindingModel) (*authorizationBindingResource, resource.CreateResponse) {
	t.Helper()
	r, resp := createBinding(t, fake, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	return r, resp
}

func readBinding(t *testing.T, r *authorizationBindingResource, state tfsdk.State) (resource.ReadResponse, authorizationBindingModel) {
	t.Helper()
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var got authorizationBindingModel
	if !resp.State.Raw.IsNull() {
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
	}
	return resp, got
}

func TestAuthorizationBindingCreateSendsTheFullSpecAndReadsBack(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	plan := bindingPlan("team-1", "", "2030-01-01T00:00:00Z")
	plan.Except = stringSetOrNull([]string{"b", "a"})
	_, resp := mustCreateBinding(t, fake, plan)

	if fake.sent["targetKind"] != "role" || fake.sent["definitionId"] != "ckrole1" {
		t.Errorf("target = %#v", fake.sent)
	}
	for _, absent := range []string{"capability", "where", "environmentRef", "scopeRef", "org", "authority"} {
		if _, ok := fake.sent[absent]; ok {
			t.Errorf("%s must not be sent: %#v", absent, fake.sent)
		}
	}
	if except, _ := fake.sent["except"].([]any); len(except) != 2 || except[0] != "a" {
		t.Errorf("except = %#v", fake.sent["except"])
	}
	var got authorizationBindingModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "binding-team-1" || got.ScopeRef.ValueString() != "org-root" ||
		got.Until.ValueString() != "2030-01-01T00:00:00Z" || got.Actions.IsUnknown() || got.ResolutionState.IsUnknown() {
		t.Errorf("unexpected state: %#v", got)
	}
}

func TestAuthorizationBindingReadBackIsNoDiff(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", "", "2030-01-01T00:00:00Z"))
	before := createResp.State.Raw.Copy()
	resp, _ := readBinding(t, r, createResp.State)
	if !resp.State.Raw.Equal(before) {
		t.Errorf("a read-back of an unchanged binding must not change state:\n%v\n%v", before, resp.State.Raw)
	}
}

func TestAuthorizationBindingNormalisedWhereIsNoDiff(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	declared := `{"attr":"env","neq":"prod"}` // the door rewrites this to doorWhere
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", declared, ""))

	var created authorizationBindingModel
	_ = createResp.State.Get(context.Background(), &created)
	if created.Where.ValueString() != declared {
		t.Errorf("where = %q, want the declared form", created.Where.ValueString())
	}
	if !sameWhere(created.WhereNormalized, jsontypes.NewNormalizedValue(doorWhere)) {
		t.Errorf("where_normalized = %q, want the door's form", created.WhereNormalized.ValueString())
	}
	// Every later read, with the door's form unchanged, keeps the declared where.
	state := createResp.State
	for i := 0; i < 2; i++ {
		resp, got := readBinding(t, r, state)
		if got.Where.ValueString() != declared {
			t.Fatalf("read %d: where = %q, the door's rewrite must not show", i, got.Where.ValueString())
		}
		state = resp.State
	}
}

func TestAuthorizationBindingOutOfBandWhereIsDetected(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	declared := `{"attr":"env","neq":"prod"}`
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", declared, ""))

	fake.held["binding-team-1"]["where"] = map[string]any{"attr": "env", "eq": "dev"}
	_, got := readBinding(t, r, createResp.State)
	if sameWhere(got.Where, jsontypes.NewNormalizedValue(declared)) {
		t.Fatalf("an out-of-band where must differ from the declared one, got %q", got.Where.ValueString())
	}
	if !sameWhere(got.Where, jsontypes.NewNormalizedValue(`{"attr":"env","eq":"dev"}`)) {
		t.Errorf("where = %q, want the door's current form", got.Where.ValueString())
	}
}

func TestAuthorizationBindingOutOfBandWhereRemovalAndAdditionAreDetected(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", `{"attr":"env","neq":"prod"}`, ""))
	delete(fake.held["binding-team-1"], "where")
	_, got := readBinding(t, r, createResp.State)
	if !got.Where.IsNull() {
		t.Errorf("a removed where must read as null, got %q", got.Where.ValueString())
	}

	fake2 := fakeBindingControlPlane(t)
	r2, createResp2 := mustCreateBinding(t, fake2, bindingPlan("team-2", "", ""))
	fake2.held["binding-team-2"]["where"] = map[string]any{"attr": "env", "eq": "dev"}
	_, got2 := readBinding(t, r2, createResp2.State)
	if got2.Where.IsNull() {
		t.Error("a where added out of band must read in state")
	}
}

func TestAuthorizationBindingOutOfBandChangeToAnotherFieldIsDetected(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", "", ""))
	fake.held["binding-team-1"]["environmentRef"] = "env-prod"
	fake.held["binding-team-1"]["except"] = []any{"x"}
	_, got := readBinding(t, r, createResp.State)
	if got.EnvironmentRef.ValueString() != "env-prod" || len(got.Except.Elements()) != 1 {
		t.Errorf("out-of-band changes must read in state: %#v", got)
	}
}

func TestAuthorizationBindingGoneReadsAsRemoved(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", "", ""))
	fake.held = map[string]map[string]any{}
	resp, _ := readBinding(t, r, createResp.State)
	if !resp.State.Raw.IsNull() {
		t.Error("a binding that is gone must leave state")
	}
}

func TestAuthorizationBindingHeldWideningWarns(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", "", ""))
	fake.status["binding-team-1"] = map[string]any{"resolutionState": "held_widening", "actions": []any{"b.read", "a.read"}}
	resp, got := readBinding(t, r, createResp.State)
	if resp.Diagnostics.WarningsCount() != 1 {
		t.Errorf("warnings = %v", resp.Diagnostics)
	}
	if got.ResolutionState.ValueString() != "held_widening" || len(got.Actions.Elements()) != 2 {
		t.Errorf("status = %#v", got)
	}
}

func TestAuthorizationBindingDeleteIsIdempotent(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	r, createResp := mustCreateBinding(t, fake, bindingPlan("team-1", "", ""))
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

func TestAuthorizationBindingConflictNamesTheBindingAndTheImportCommand(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	fake.refuseStatus = http.StatusConflict
	fake.refuseBody = map[string]any{"code": "AUTHORIZATION_BINDING_ALREADY_EXISTS", "message": "already exists", "bindingId": "binding-existing"}
	_, resp := createBinding(t, fake, bindingPlan("team-1", "", ""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a 409 must fail the create")
	}
	d := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(d, "binding-existing") || !strings.Contains(d, "terraform import xema_authorization_binding.<name> binding-existing") {
		t.Errorf("detail = %q", d)
	}
	if len(fake.held) != 0 {
		t.Error("nothing is adopted or written")
	}
}

func TestAuthorizationBindingRefusedByTheDoorIsFinal(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	fake.refuseStatus = http.StatusForbidden
	fake.refuseBody = map[string]any{"code": "TOKEN_CLASS_NOT_PERMITTED", "message": "service tokens may not grant"}
	_, resp := createBinding(t, fake, bindingPlan("team-1", "", ""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a 403 must fail the create")
	}
	e := resp.Diagnostics.Errors()[0]
	if !strings.Contains(e.Summary(), "may not grant") || !strings.Contains(e.Detail(), "TOKEN_CLASS_NOT_PERMITTED") ||
		!strings.Contains(e.Detail(), "service tokens may not grant") {
		t.Errorf("diagnostic = %q / %q", e.Summary(), e.Detail())
	}
}

func TestAuthorizationBindingUnknownTargetIsAnAttributeError(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	fake.refuseStatus = http.StatusNotFound
	fake.refuseBody = map[string]any{"code": "BINDING_DEFINITION_NOT_FOUND", "message": "no such role"}
	_, resp := createBinding(t, fake, bindingPlan("team-1", "", ""))
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "Binding target not found" {
		t.Errorf("diagnostics = %v", resp.Diagnostics)
	}
}

func TestAuthorizationBindingImportReadsTheServer(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	fake.held["binding-1"] = map[string]any{
		"targetKind": "capability",
		"capability": "billing.read",
		"principal":  map[string]any{"kind": "membership", "ref": "m-1"},
		"scopeRef":   "org-root",
		"where":      map[string]any{"attr": "env", "eq": "dev"},
		"except":     []any{"billing.refund"},
	}
	ctx := context.Background()
	r := newBindingResource(fake)
	sch, obj := bindingSchema(t, r)

	importResp := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "binding-1"}, &importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("import: %v", importResp.Diagnostics)
	}
	_, got := readBinding(t, r, importResp.State)
	if got.TargetKind.ValueString() != "capability" || got.Capability.ValueString() != "billing.read" ||
		!got.DefinitionID.IsNull() || got.Principal.Ref.ValueString() != "m-1" ||
		!sameWhere(got.Where, jsontypes.NewNormalizedValue(`{"attr":"env","eq":"dev"}`)) ||
		!sameWhere(got.WhereNormalized, got.Where) || len(got.Except.Elements()) != 1 {
		t.Errorf("unexpected state: %#v", got)
	}
}

func TestAuthorizationBindingMovesFromRoleAssignment(t *testing.T) {
	ctx := context.Background()
	fake := fakeBindingControlPlane(t)
	fake.held["binding-1"] = map[string]any{
		"targetKind":   "role",
		"definitionId": "ckrole1",
		"principal":    map[string]any{"kind": "team", "ref": "team-1"},
		"scopeRef":     "org-root",
	}
	r := newBindingResource(fake)
	targetSchema, targetObj := bindingSchema(t, r)

	movers := r.MoveState(ctx)
	if len(movers) != 1 || movers[0].SourceSchema == nil {
		t.Fatalf("movers = %#v", movers)
	}
	sourceSchema := *movers[0].SourceSchema
	source := tfsdk.State{Schema: sourceSchema, Raw: tftypes.NewValue(sourceSchema.Type().TerraformType(ctx), nil)}
	old := roleAssignmentModel{
		ID:             types.StringValue("binding-1"),
		DefinitionID:   types.StringValue("ckrole1"),
		Principal:      &roleAssignmentPrincipalModel{Kind: types.StringValue("team"), Ref: types.StringValue("team-1")},
		ScopeRef:       types.StringValue("org-root"),
		EnvironmentRef: types.StringNull(),
		Until:          types.StringNull(),
	}
	if diags := source.Set(ctx, &old); diags.HasError() {
		t.Fatalf("source: %v", diags)
	}

	resp := resource.MoveStateResponse{TargetState: tfsdk.State{Schema: targetSchema, Raw: tftypes.NewValue(targetObj, nil)}}
	movers[0].StateMover(ctx, resource.MoveStateRequest{SourceTypeName: "xema_role_assignment", SourceState: &source}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("move: %v", resp.Diagnostics)
	}
	var moved authorizationBindingModel
	if diags := resp.TargetState.Get(ctx, &moved); diags.HasError() {
		t.Fatalf("target: %v", diags)
	}
	if moved.ID.ValueString() != "binding-1" || moved.TargetKind.ValueString() != "role" ||
		moved.DefinitionID.ValueString() != "ckrole1" || moved.Principal.Ref.ValueString() != "team-1" {
		t.Errorf("moved = %#v", moved)
	}
	// The first read after the move is a clean read-back of the same binding.
	_, got := readBinding(t, r, resp.TargetState)
	if got.ID.ValueString() != "binding-1" || !got.Where.IsNull() {
		t.Errorf("after move = %#v", got)
	}

	// Any other source is not this mover's.
	other := resource.MoveStateResponse{TargetState: tfsdk.State{Schema: targetSchema, Raw: tftypes.NewValue(targetObj, nil)}}
	movers[0].StateMover(ctx, resource.MoveStateRequest{SourceTypeName: "xema_team", SourceState: &source}, &other)
	if !other.TargetState.Raw.IsNull() || other.Diagnostics.HasError() {
		t.Error("only xema_role_assignment moves here")
	}
}

func TestAuthorizationBindingMovesFromRoleAssignmentWithNullPrincipal(t *testing.T) {
	ctx := context.Background()
	r := newBindingResource(fakeBindingControlPlane(t))
	targetSchema, targetObj := bindingSchema(t, r)

	movers := r.MoveState(ctx)
	sourceSchema := *movers[0].SourceSchema
	source := tfsdk.State{Schema: sourceSchema, Raw: tftypes.NewValue(sourceSchema.Type().TerraformType(ctx), nil)}
	old := roleAssignmentModel{
		ID:             types.StringValue("binding-2"),
		DefinitionID:   types.StringValue("ckrole1"),
		ScopeRef:       types.StringValue("org-root"),
		EnvironmentRef: types.StringNull(),
		Until:          types.StringNull(),
	}
	if diags := source.Set(ctx, &old); diags.HasError() {
		t.Fatalf("source: %v", diags)
	}

	resp := resource.MoveStateResponse{TargetState: tfsdk.State{Schema: targetSchema, Raw: tftypes.NewValue(targetObj, nil)}}
	movers[0].StateMover(ctx, resource.MoveStateRequest{SourceTypeName: "xema_role_assignment", SourceState: &source}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("move: %v", resp.Diagnostics)
	}
	var moved authorizationBindingModel
	if diags := resp.TargetState.Get(ctx, &moved); diags.HasError() {
		t.Fatalf("target: %v", diags)
	}
	if moved.ID.ValueString() != "binding-2" || moved.Principal != nil {
		t.Errorf("a null principal moves as null, got %#v", moved)
	}
}

func TestAuthorizationBindingUpdateRefusesAnythingButASpellingChange(t *testing.T) {
	ctx := context.Background()
	r := &authorizationBindingResource{}
	sch, obj := bindingSchema(t, r)
	state := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := state.Set(ctx, ptr(bindingPlan("team-1", "", ""))); diags.HasError() {
		t.Fatal(diags)
	}
	plan := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := plan.Set(ctx, ptr(bindingPlan("team-2", "", ""))); diags.HasError() {
		t.Fatal(diags)
	}
	resp := resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Error("a change of principal has no update")
	}
}

func TestAuthorizationBindingUpdateOfASpellingOnlyChangeMakesNoCallAndKeepsThePlannedSpelling(t *testing.T) {
	const id = "0b6f7f3e-5a0c-4a53-9f55-1f0c2f6d9a11"
	ctx := context.Background()
	r := &authorizationBindingResource{} // no client: any call would panic
	sch, obj := bindingSchema(t, r)
	prior := bindingPlan("service:"+id, "", "")
	prior.ID = types.StringValue("b1")
	prior.Principal.Kind = types.StringValue("subject")
	state := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := state.Set(ctx, &prior); diags.HasError() {
		t.Fatal(diags)
	}
	planned := bindingPlan("service-principal:"+id, "", "")
	planned.Principal.Kind = types.StringValue("subject")
	plan := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := plan.Set(ctx, &planned); diags.HasError() {
		t.Fatal(diags)
	}
	resp := resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	var got authorizationBindingModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.Principal.Ref.ValueString() != "service-principal:"+id || got.ID.ValueString() != "b1" {
		t.Errorf("state = %+v, want the planned spelling and the prior id", got)
	}
}

func TestPrincipalRequiresReplace(t *testing.T) {
	const id = "0b6f7f3e-5a0c-4a53-9f55-1f0c2f6d9a11"
	const other = "1c7a8a4f-6b1d-4b64-8a66-2a1d3a7e0b22"
	principal := func(kind, ref string) types.Object {
		return types.ObjectValueMust(
			map[string]attr.Type{"kind": types.StringType, "ref": principalRefType{}},
			map[string]attr.Value{"kind": types.StringValue(kind), "ref": newPrincipalRef(ref)})
	}
	cases := []struct {
		name        string
		plan, state types.Object
		want        bool
	}{
		{"spelling only", principal("subject", "service-principal:"+id), principal("subject", "service:"+id), false},
		{"spelling only, back", principal("subject", "service:"+id), principal("subject", "service-principal:"+id), false},
		{"another uuid", principal("subject", "service-principal:"+other), principal("subject", "service:"+id), true},
		{"team service ref respelled", principal("team", "service-principal:"+id), principal("team", "service:"+id), true},
		{"another kind", principal("team", "service:"+id), principal("subject", "service:"+id), true},
		{"another ref", principal("team", "team-2"), principal("team", "team-1"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var resp objectplanmodifier.RequiresReplaceIfFuncResponse
			principalRequiresReplace(context.Background(), planmodifier.ObjectRequest{PlanValue: c.plan, StateValue: c.state}, &resp)
			if resp.RequiresReplace != c.want {
				t.Errorf("RequiresReplace = %v, want %v", resp.RequiresReplace, c.want)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestAuthorizationBindingSchemaReplacesOnEveryUserField(t *testing.T) {
	sch, _ := bindingSchema(t, &authorizationBindingResource{})
	for _, name := range []string{"target_kind", "definition_id", "capability", "role_name", "environment_ref", "until", "scope_ref", "where"} {
		attr, ok := sch.Attributes[name].(schema.StringAttribute)
		if !ok || len(attr.PlanModifiers) == 0 {
			t.Errorf("%s must replace the resource", name)
		}
	}
	if except, ok := sch.Attributes["except"].(schema.SetAttribute); !ok || len(except.PlanModifiers) == 0 {
		t.Error("except must replace the resource")
	}
	if principal, ok := sch.Attributes["principal"].(schema.SingleNestedAttribute); !ok || !principal.IsRequired() || len(principal.PlanModifiers) == 0 {
		t.Error("principal must be required and replace the resource")
	}
	for _, name := range []string{"id", "actions", "resolution_state", "where_normalized"} {
		if a := sch.Attributes[name]; !a.IsComputed() || a.IsOptional() {
			t.Errorf("%s must be Computed and not Optional", name)
		}
	}
	for _, name := range []string{"org", "org_id", "authority", "grantor"} {
		if _, ok := sch.Attributes[name]; ok {
			t.Errorf("%s must not exist: the org and the authority are the credential's", name)
		}
	}
}

func TestAuthorizationBindingValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &authorizationBindingResource{}
	sch, obj := bindingSchema(t, r)
	str := func(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	cases := []struct {
		name       string
		kind       any
		definition any
		capability any
		where      any
		wantErr    bool
	}{
		{"role", nil, "d1", nil, nil, false},
		{"capability", "capability", nil, "c1", nil, false},
		{"role needs a definition", "role", nil, nil, nil, true},
		{"role refuses a capability", "role", "d1", "c1", nil, true},
		{"capability refuses a definition", "capability", "d1", "c1", nil, true},
		{"unknown kind", "group", "d1", nil, nil, true},
		{"where must be an object", "role", "d1", nil, `[1]`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			attrs := map[string]tftypes.Value{}
			for name, typ := range obj.AttributeTypes {
				attrs[name] = tftypes.NewValue(typ, nil)
			}
			attrs["target_kind"] = str(c.kind)
			attrs["definition_id"] = str(c.definition)
			attrs["capability"] = str(c.capability)
			attrs["where"] = str(c.where)
			attrs["principal"] = tftypes.NewValue(obj.AttributeTypes["principal"], map[string]tftypes.Value{
				"kind": str("team"), "ref": str("t1"),
			})
			resp := resource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(obj, attrs)}}, &resp)
			if resp.Diagnostics.HasError() != c.wantErr {
				t.Errorf("errors = %v, want error %v", resp.Diagnostics, c.wantErr)
			}
		})
	}
}

func TestAuthorizationBindingForbiddenHintNamesWhatTheRefusalAsks(t *testing.T) {
	cases := map[string]string{
		"service-principal-lacks-receiving-operation": "through a role binding",
		"CONFERRAL_NOT_COVERED":                       "may delegate",
		"TOKEN_CLASS_NOT_PERMITTED":                   "authority to grant",
	}
	for code, want := range cases {
		fake := fakeBindingControlPlane(t)
		fake.refuseStatus = http.StatusForbidden
		fake.refuseBody = map[string]any{"code": code, "message": "refused"}
		_, resp := createBinding(t, fake, bindingPlan("team-1", "", ""))
		if !resp.Diagnostics.HasError() {
			t.Fatalf("%s: a 403 must fail the create", code)
		}
		if detail := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, want) || !strings.Contains(detail, code) {
			t.Errorf("%s: detail = %q, want it to contain %q", code, detail, want)
		}
	}
	if strings.Contains(forbiddenHint("service-principal-lacks-receiving-operation"), "delegate") {
		t.Error("the gate's refusal must not blame delegable holdings")
	}
}

// namedPlan is the plan of a binding of the installed biome role roleName to team principalRef.
func namedPlan(principalRef, roleName string) authorizationBindingModel {
	m := bindingPlan(principalRef, "", "")
	m.TargetKind = types.StringValue(bindingTargetNamed)
	m.DefinitionID = types.StringNull()
	m.RoleName = types.StringValue(roleName)
	return m
}

func TestAuthorizationBindingNamedRoleIsSentAndReadsBack(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	r, resp := mustCreateBinding(t, fake, namedPlan("team-1", "field-reporting:finance-manager"))
	if fake.sent["targetKind"] != "named" || fake.sent["roleName"] != "field-reporting:finance-manager" {
		t.Errorf("target = %#v", fake.sent)
	}
	if _, ok := fake.sent["definitionId"]; ok {
		t.Errorf("a named binding sends no definitionId: %#v", fake.sent)
	}
	var got authorizationBindingModel
	_ = resp.State.Get(context.Background(), &got)
	if got.RoleName.ValueString() != "field-reporting:finance-manager" || !got.DefinitionID.IsNull() || got.TargetKind.ValueString() != "named" {
		t.Errorf("state = %#v", got)
	}
	before := resp.State.Raw.Copy()
	readResp, _ := readBinding(t, r, resp.State)
	if !readResp.State.Raw.Equal(before) {
		t.Error("a read-back of an unchanged named binding must not change state")
	}
}

// modifyBindingPlan runs ModifyPlan for plan over state (nil for a new binding), with requiresReplace as the
// attribute plan modifiers left it.
func modifyBindingPlan(t *testing.T, r *authorizationBindingResource, state *tfsdk.State, plan authorizationBindingModel, requiresReplace bool) resource.ModifyPlanResponse {
	t.Helper()
	ctx := context.Background()
	sch, obj := bindingSchema(t, r)
	p := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	st := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if state != nil {
		st = *state
	}
	resp := resource.ModifyPlanResponse{Plan: p}
	if requiresReplace {
		resp.RequiresReplace = path.Paths{path.Root("role_name")}
	}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{Config: tfsdk.Config{Schema: sch, Raw: p.Raw}, Plan: p, State: st}, &resp)
	return resp
}

func TestAuthorizationBindingPlanFailsForARoleNoInstalledBiomeOffers(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	fake.offered = map[string]bool{"field-reporting:finance-manager": true}
	r := newBindingResource(fake)

	resp := modifyBindingPlan(t, r, nil, namedPlan("team-1", "field-reporting:no-such-role"), false)
	if !resp.Diagnostics.HasError() {
		t.Fatal("an unknown role must fail the plan")
	}
	e := resp.Diagnostics.Errors()[0]
	if e.Summary() != "Role name does not resolve" || !strings.Contains(e.Detail(), "ROLE_NAME_UNRESOLVED") ||
		!strings.Contains(e.Detail(), `biome "field-reporting"`) || !strings.Contains(e.Detail(), `"no-such-role"`) {
		t.Errorf("diagnostic must name the biome and the role: %q / %q", e.Summary(), e.Detail())
	}
	if got := fake.resolvableChecks[0]; got["targetKind"] != "named" || got["roleName"] != "field-reporting:no-such-role" {
		t.Errorf("resolvable asked about %#v", got)
	}

	resp = modifyBindingPlan(t, r, nil, namedPlan("team-1", "no-such-biome:finance-manager"), false)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), `biome "no-such-biome"`) {
		t.Errorf("an unknown biome must fail the plan, naming it: %v", resp.Diagnostics)
	}

	if resp := modifyBindingPlan(t, r, nil, namedPlan("team-1", "field-reporting:finance-manager"), false); resp.Diagnostics.HasError() {
		t.Errorf("an offered role plans: %v", resp.Diagnostics)
	}
}

func TestAuthorizationBindingPlanAsksOnlyWhenTheBindingIsCreated(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	fake.offered = map[string]bool{"field-reporting:finance-manager": true}
	r, createResp := mustCreateBinding(t, fake, namedPlan("team-1", "field-reporting:finance-manager"))
	var planned authorizationBindingModel
	_ = createResp.State.Get(context.Background(), &planned)

	// The biome is uninstalled: the standing binding grants nothing and stays; an unchanged plan does not fail.
	fake.offered = map[string]bool{}
	if resp := modifyBindingPlan(t, r, &createResp.State, planned, false); resp.Diagnostics.HasError() || len(fake.resolvableChecks) != 0 {
		t.Errorf("an unchanged binding must not be checked: %v, %d checks", resp.Diagnostics, len(fake.resolvableChecks))
	}
	// A replacement creates a binding, so it is checked.
	if resp := modifyBindingPlan(t, r, &createResp.State, planned, true); !resp.Diagnostics.HasError() {
		t.Error("a replacement naming a role no biome offers must fail the plan")
	}
}

func TestAuthorizationBindingPlanDoesNotCheckOtherTargets(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	if resp := modifyBindingPlan(t, newBindingResource(fake), nil, bindingPlan("team-1", "", ""), false); resp.Diagnostics.HasError() || len(fake.resolvableChecks) != 0 {
		t.Errorf("a definition binding is not checked by name: %v, %d checks", resp.Diagnostics, len(fake.resolvableChecks))
	}
}

func TestAuthorizationBindingPlanCheckOnAnOlderControlPlaneWarns(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	r := &authorizationBindingResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	resp := modifyBindingPlan(t, r, nil, namedPlan("team-1", "field-reporting:finance-manager"), false)
	if resp.Diagnostics.HasError() || len(resp.Diagnostics.Warnings()) != 1 {
		t.Errorf("a control plane without the check leaves the door to judge, with a warning: %v", resp.Diagnostics)
	}
}

func TestAuthorizationBindingCreateNamingAnUnresolvedRoleIsAnAttributeError(t *testing.T) {
	fake := fakeBindingControlPlane(t)
	fake.refuseStatus = http.StatusUnprocessableEntity
	fake.refuseBody = map[string]any{"code": "ROLE_NAME_UNRESOLVED", "message": "Role \"x\" of biome \"y\" (y:x) is not offered", "biome": "y", "role": "x"}
	_, resp := createBinding(t, fake, namedPlan("team-1", "y:x"))
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "Role name does not resolve" {
		t.Errorf("diagnostics = %v", resp.Diagnostics)
	}
}

func TestAuthorizationBindingValidateConfigNamedRole(t *testing.T) {
	ctx := context.Background()
	r := &authorizationBindingResource{}
	sch, obj := bindingSchema(t, r)
	str := func(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	cases := []struct {
		name       string
		roleName   any
		definition any
		wantErr    string
	}{
		{"a biome role by name", "field-reporting:finance-manager", nil, ""},
		{"named needs role_name", nil, nil, "Missing target"},
		{"named refuses a definition", "field-reporting:finance-manager", "d1", "Conflicting target"},
		{"not domain:role", "FinanceManager", nil, "Invalid role_name"},
		{"no role", "field-reporting:", nil, "Invalid role_name"},
		{"reserved domain", "builtin:admin", nil, "Invalid role_name"},
		{"reserved hyphenated domain", "built-in:admin", nil, "Invalid role_name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			attrs := map[string]tftypes.Value{}
			for name, typ := range obj.AttributeTypes {
				attrs[name] = tftypes.NewValue(typ, nil)
			}
			attrs["target_kind"] = str("named")
			attrs["role_name"] = str(c.roleName)
			attrs["definition_id"] = str(c.definition)
			attrs["principal"] = tftypes.NewValue(obj.AttributeTypes["principal"], map[string]tftypes.Value{
				"kind": str("team"), "ref": str("t1"),
			})
			resp := resource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(obj, attrs)}}, &resp)
			if c.wantErr == "" {
				if resp.Diagnostics.HasError() {
					t.Errorf("errors = %v", resp.Diagnostics)
				}
				return
			}
			if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != c.wantErr {
				t.Errorf("errors = %v, want %q", resp.Diagnostics, c.wantErr)
			}
		})
	}
}

func TestAuthorizationBindingValidateConfigWarnsOnServiceRef(t *testing.T) {
	ctx := context.Background()
	r := &authorizationBindingResource{}
	sch, obj := bindingSchema(t, r)
	str := func(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	const id = "0b6f7f3e-5a0c-4a53-9f55-1f0c2f6d9a11"
	cases := []struct {
		name     string
		kind     string
		ref      string
		wantWarn bool
	}{
		{"service uuid warns", "subject", "service:" + id, true},
		{"service-principal uuid is clean", "subject", "service-principal:" + id, false},
		{"workload name is clean", "subject", "service:billing", false},
		{"other kind is clean", "team", "service:" + id, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			attrs := map[string]tftypes.Value{}
			for name, typ := range obj.AttributeTypes {
				attrs[name] = tftypes.NewValue(typ, nil)
			}
			attrs["definition_id"] = str("d1")
			attrs["principal"] = tftypes.NewValue(obj.AttributeTypes["principal"], map[string]tftypes.Value{
				"kind": str(c.kind), "ref": str(c.ref),
			})
			resp := resource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(obj, attrs)}}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}
			if got := resp.Diagnostics.WarningsCount() == 1; got != c.wantWarn {
				t.Errorf("warnings = %v, want warning %v", resp.Diagnostics, c.wantWarn)
			}
			if c.wantWarn {
				detail := resp.Diagnostics.Warnings()[0].Detail()
				if !strings.Contains(detail, "service-principal:<id>") || !strings.Contains(detail, "deprecated") || !strings.Contains(detail, "no replacement") || strings.Contains(detail, "replaced on every plan") {
					t.Errorf("warning must name the stored form, say the spelling is deprecated and the rename is in place: %v", resp.Diagnostics)
				}
			}
		})
	}
}
