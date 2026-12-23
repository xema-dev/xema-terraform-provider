// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

type relationshipServer struct {
	*httptest.Server
	sent map[string]any
	// held is the assignments the server holds, by physical id.
	held map[string]map[string]any
	// refuse answers a create with this status and body instead of writing.
	refuseStatus int
	refuseBody   map[string]any
	// defaultExpiry is set by the door on a create that declares no end.
	defaultExpiry string
	// failRead answers every read with a 500.
	failRead bool
	deletes  int
}

// fakeRelationshipControlPlane answers as the authorization-relationship kind
// does: the physical id is the assignment id, the read-back adds who and when,
// and an absent assignment reads 404, and so does deleting one that is gone.
func fakeRelationshipControlPlane(t *testing.T) *relationshipServer {
	t.Helper()
	const base = "/control-plane/resources/authorization-relationship"
	fake := &relationshipServer{held: map[string]map[string]any{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, base+"/")
		switch {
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
			physicalID := fmt.Sprintf("assignment-%d", len(fake.held)+1)
			held := map[string]any{}
			for k, v := range body.Spec {
				held[k] = v
			}
			held["assignedBy"] = "user-admin"
			held["assignedAt"] = "2026-01-02T03:04:05Z"
			// The door answers a declared end in its own format, and its
			// default end as it minted it.
			if expires, ok := held["expiresAt"].(string); ok {
				held["expiresAt"] = strings.Replace(expires, "Z", ".000Z", 1)
			} else if fake.defaultExpiry != "" {
				held["expiresAt"] = fake.defaultExpiry
			}
			fake.held[physicalID] = held
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "authorization-relationship", "physicalId": physicalID, "managedKey": physicalID})
		case r.Method == http.MethodDelete:
			fake.deletes++
			if fake.held[id] == nil {
				http.NotFound(w, r)
				return
			}
			delete(fake.held, id)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && fake.failRead:
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodGet && fake.held[id] != nil:
			writeData(w, map[string]any{"kind": "authorization-relationship", "physicalId": id, "managedKey": id, "spec": fake.held[id]})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func relationshipSchema(t *testing.T, r *authorizationRelationshipResource) (schema.Schema, tftypes.Object) {
	t.Helper()
	ctx := context.Background()
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	return sr.Schema, sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
}

// relationshipPlan is the plan of a granted_user relation on one application
// for the subject kind and ref ("" for none); expires is "" for no end.
func relationshipPlan(kind, ref, expires string) authorizationRelationshipModel {
	return authorizationRelationshipModel{
		ID:         types.StringUnknown(),
		Object:     &authorizationRelationshipObjectModel{Type: types.StringValue("app-platform_application"), ID: types.StringValue("org-1|my-app")},
		Relation:   types.StringValue("granted_user"),
		Subject:    &authorizationRelationshipSubjectModel{Kind: types.StringValue(kind), Ref: strOrNull(ref)},
		ExpiresAt:  strOrNull(expires),
		AssignedBy: types.StringUnknown(),
		AssignedAt: types.StringUnknown(),
	}
}

func newRelationshipResource(fake *relationshipServer) *authorizationRelationshipResource {
	return &authorizationRelationshipResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
}

func createRelationship(t *testing.T, fake *relationshipServer, plan authorizationRelationshipModel) (*authorizationRelationshipResource, resource.CreateResponse) {
	t.Helper()
	ctx := context.Background()
	r := newRelationshipResource(fake)
	sch, obj := relationshipSchema(t, r)
	p := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: p}, &resp)
	return r, resp
}

func mustCreateRelationship(t *testing.T, fake *relationshipServer, plan authorizationRelationshipModel) (*authorizationRelationshipResource, resource.CreateResponse) {
	t.Helper()
	r, resp := createRelationship(t, fake, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	return r, resp
}

func TestAuthorizationRelationshipCreateSendsExactlyTheSpecForEachSubjectKind(t *testing.T) {
	cases := []struct {
		name        string
		kind, ref   string
		wantSubject map[string]any
	}{
		{"member", "member", "user-1", map[string]any{"kind": "member", "userId": "user-1"}},
		{"team", "team", "team-1", map[string]any{"kind": "team", "teamId": "team-1"}},
		{"org-guests", "org-guests", "", map[string]any{"kind": "org-guests"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := fakeRelationshipControlPlane(t)
			_, resp := mustCreateRelationship(t, fake, relationshipPlan(c.kind, c.ref, "2030-01-01T00:00:00Z"))

			want := map[string]any{
				"object":    map[string]any{"type": "app-platform_application", "id": "org-1|my-app"},
				"relation":  "granted_user",
				"subject":   c.wantSubject,
				"expiresAt": "2030-01-01T00:00:00Z",
			}
			gotJSON, _ := json.Marshal(fake.sent)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("sent = %s, want %s", gotJSON, wantJSON)
			}

			var got authorizationRelationshipModel
			if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
				t.Fatalf("state: %v", diags)
			}
			if got.ID.ValueString() != "assignment-1" || got.AssignedBy.ValueString() != "user-admin" ||
				got.AssignedAt.ValueString() != "2026-01-02T03:04:05Z" {
				t.Errorf("computed = %#v", got)
			}
			if got.ExpiresAt.ValueString() != "2030-01-01T00:00:00Z" {
				t.Errorf("the same instant keeps the declared form, got %q", got.ExpiresAt.ValueString())
			}
			if got.Subject.Kind.ValueString() != c.kind || got.Subject.Ref.ValueString() != c.ref {
				t.Errorf("subject = %#v", got.Subject)
			}
		})
	}
}

func TestAuthorizationRelationshipWithoutEndSendsNoExpiresAt(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	_, resp := mustCreateRelationship(t, fake, relationshipPlan("org-guests", "", ""))
	if _, ok := fake.sent["expiresAt"]; ok {
		t.Errorf("expiresAt must not be sent: %#v", fake.sent)
	}
	for _, absent := range []string{"org", "authority"} {
		if _, ok := fake.sent[absent]; ok {
			t.Errorf("%s must not be sent: %#v", absent, fake.sent)
		}
	}
	var got authorizationRelationshipModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if !got.ExpiresAt.IsNull() || !got.Subject.Ref.IsNull() {
		t.Errorf("unset values stay null: %#v", got)
	}
}

func TestAuthorizationRelationshipGoneReadsAsRemoved(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	r, created := mustCreateRelationship(t, fake, relationshipPlan("team", "team-1", ""))
	delete(fake.held, "assignment-1")

	resp := resource.ReadResponse{State: created.State}
	r.Read(context.Background(), resource.ReadRequest{State: created.State}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Error("an absent assignment must be removed from state")
	}
}

func TestAuthorizationRelationshipDeleteEndsAndIsIdempotent(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	r, created := mustCreateRelationship(t, fake, relationshipPlan("member", "user-1", ""))

	for i := 0; i < 2; i++ {
		resp := resource.DeleteResponse{State: created.State}
		r.Delete(context.Background(), resource.DeleteRequest{State: created.State}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("delete %d: %v", i, resp.Diagnostics)
		}
	}
	if fake.deletes != 2 || len(fake.held) != 0 {
		t.Errorf("deletes = %d, held = %v", fake.deletes, fake.held)
	}
}

func TestAuthorizationRelationshipImportReadsTheServer(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	fake.held["assignment-9"] = map[string]any{
		"object":     map[string]any{"type": "app-platform_application", "id": "org-1|my-app"},
		"relation":   "granted_user",
		"subject":    map[string]any{"kind": "team", "teamId": "team-7"},
		"assignedBy": "user-admin",
		"assignedAt": "2026-01-02T03:04:05Z",
		"expiresAt":  "2030-01-01T00:00:00Z",
	}
	ctx := context.Background()
	r := newRelationshipResource(fake)
	sch, obj := relationshipSchema(t, r)

	importResp := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "assignment-9"}, &importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("import: %v", importResp.Diagnostics)
	}
	resp := resource.ReadResponse{State: importResp.State}
	r.Read(ctx, resource.ReadRequest{State: importResp.State}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var got authorizationRelationshipModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "assignment-9" || got.Object.ID.ValueString() != "org-1|my-app" ||
		got.Object.Type.ValueString() != "app-platform_application" || got.Relation.ValueString() != "granted_user" ||
		got.Subject.Kind.ValueString() != "team" || got.Subject.Ref.ValueString() != "team-7" ||
		got.AssignedBy.ValueString() != "user-admin" || got.AssignedAt.ValueString() != "2026-01-02T03:04:05Z" ||
		got.ExpiresAt.ValueString() != "2030-01-01T00:00:00Z" {
		t.Errorf("imported = %#v", got)
	}
}

func TestAuthorizationRelationshipConflictGivesTheImportHint(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	fake.refuseStatus = http.StatusConflict
	fake.refuseBody = map[string]any{"code": "AUTHORIZATION_RELATIONSHIP_ALREADY_EXISTS", "message": "already assigned"}
	_, resp := createRelationship(t, fake, relationshipPlan("team", "team-1", ""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a 409 must fail the create")
	}
	d := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(d, "terraform import xema_authorization_relationship.<name> <assignment-id>") ||
		!strings.Contains(d, "AUTHORIZATION_RELATIONSHIP_ALREADY_EXISTS") {
		t.Errorf("detail = %q", d)
	}
	if len(fake.held) != 0 {
		t.Error("nothing is adopted or written")
	}
}

func TestAuthorizationRelationshipShorteningExistingAccessSaysToChangeTheShare(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	fake.refuseStatus = http.StatusConflict
	fake.refuseBody = map[string]any{"code": "expiry_shortens_access", "message": "would end sooner"}
	_, resp := createRelationship(t, fake, relationshipPlan("team", "team-1", "2030-01-01T00:00:00Z"))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a 409 must fail the create")
	}
	d := resp.Diagnostics.Errors()[0].Detail()
	for _, want := range []string{"expiry_shortens_access", "would end sooner", "End or change the existing share first", "not retried"} {
		if !strings.Contains(d, want) {
			t.Errorf("detail lacks %q: %q", want, d)
		}
	}
}

func TestAuthorizationRelationshipRefusalsAreFinalAndShowCodeAndMessage(t *testing.T) {
	cases := []struct {
		status int
		code   string
	}{
		{http.StatusForbidden, "service-principal-lacks-receiving-operation"},
		{http.StatusNotFound, "object_not_in_org"},
		{http.StatusUnprocessableEntity, "relation_not_admin_assignable"},
		{http.StatusUnprocessableEntity, "tuple_not_admitted_by_model"},
	}
	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			fake := fakeRelationshipControlPlane(t)
			fake.refuseStatus = c.status
			fake.refuseBody = map[string]any{"code": c.code, "message": "refused for a reason"}
			_, resp := createRelationship(t, fake, relationshipPlan("org-guests", "", ""))
			if !resp.Diagnostics.HasError() {
				t.Fatalf("a %d must fail the create", c.status)
			}
			d := resp.Diagnostics.Errors()[0].Detail()
			if !strings.Contains(d, c.code) || !strings.Contains(d, "refused for a reason") || !strings.Contains(d, "final") {
				t.Errorf("detail = %q", d)
			}
		})
	}
}

func TestAuthorizationRelationshipReadBackFailureKeepsTheCreatedAssignmentInState(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	fake.failRead = true
	_, resp := createRelationship(t, fake, relationshipPlan("team", "team-1", ""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a failed read-back must fail the create")
	}
	var got authorizationRelationshipModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "assignment-1" || got.Subject.Ref.ValueString() != "team-1" || got.Relation.ValueString() != "granted_user" {
		t.Errorf("state = %#v", got)
	}
}

func TestAuthorizationRelationshipUnsetExpiresAtTakesTheDoorsValueWithoutReplacing(t *testing.T) {
	fake := fakeRelationshipControlPlane(t)
	fake.defaultExpiry = "2031-06-01T00:00:00Z"
	plan := relationshipPlan("member", "user-1", "")
	plan.ExpiresAt = types.StringUnknown()
	r, created := mustCreateRelationship(t, fake, plan)
	if _, ok := fake.sent["expiresAt"]; ok {
		t.Errorf("an unset expires_at must not be sent: %#v", fake.sent)
	}

	var got authorizationRelationshipModel
	if diags := created.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ExpiresAt.ValueString() != fake.defaultExpiry {
		t.Fatalf("expires_at = %q, want the door's value", got.ExpiresAt.ValueString())
	}

	// A read keeps the door's value: no drift.
	resp := resource.ReadResponse{State: created.State}
	r.Read(context.Background(), resource.ReadRequest{State: created.State}, &resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.Equal(created.State.Raw) {
		t.Errorf("read drifted: %v", resp.Diagnostics)
	}

	// A re-plan with the same config (expires_at null, so planned unknown) takes the
	// state value, and the replace modifier then sees no change.
	attr, ok := r.schemaExpiresAt(t)
	if !ok {
		t.Fatal("expires_at must be a string attribute")
	}
	req := planmodifier.StringRequest{
		ConfigValue: types.StringNull(),
		PlanValue:   types.StringUnknown(),
		StateValue:  got.ExpiresAt,
		State:       created.State,
		Plan:        tfsdk.Plan{Schema: created.State.Schema, Raw: created.State.Raw},
	}
	for _, m := range attr.PlanModifiers {
		out := &planmodifier.StringResponse{PlanValue: req.PlanValue}
		m.PlanModifyString(context.Background(), req, out)
		req.PlanValue = out.PlanValue
		if out.RequiresReplace {
			t.Fatal("an unset expires_at the door filled must not plan a replace")
		}
	}
	if req.PlanValue.ValueString() != fake.defaultExpiry {
		t.Errorf("planned = %q, want the state value", req.PlanValue.ValueString())
	}

	// A configured value that differs still replaces.
	req.ConfigValue = types.StringValue("2032-01-01T00:00:00Z")
	req.PlanValue = req.ConfigValue
	replaced := false
	for _, m := range attr.PlanModifiers {
		out := &planmodifier.StringResponse{PlanValue: req.PlanValue}
		m.PlanModifyString(context.Background(), req, out)
		replaced = replaced || out.RequiresReplace
	}
	if !replaced {
		t.Error("a changed configured expires_at must replace")
	}
}

func (r *authorizationRelationshipResource) schemaExpiresAt(t *testing.T) (schema.StringAttribute, bool) {
	t.Helper()
	sch, _ := relationshipSchema(t, r)
	attr, ok := sch.Attributes["expires_at"].(schema.StringAttribute)
	return attr, ok
}

func TestAuthorizationRelationshipUpdateIsRefused(t *testing.T) {
	resp := resource.UpdateResponse{}
	(&authorizationRelationshipResource{}).Update(context.Background(), resource.UpdateRequest{}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Error("update must be refused")
	}
}

func TestAuthorizationRelationshipSchemaReplacesOnEveryUserField(t *testing.T) {
	sch, _ := relationshipSchema(t, &authorizationRelationshipResource{})
	for _, name := range []string{"relation", "expires_at"} {
		attr, ok := sch.Attributes[name].(schema.StringAttribute)
		if !ok || len(attr.PlanModifiers) == 0 {
			t.Errorf("%s must replace the resource", name)
		}
	}
	for _, name := range []string{"object", "subject"} {
		nested, ok := sch.Attributes[name].(schema.SingleNestedAttribute)
		if !ok || !nested.IsRequired() || len(nested.PlanModifiers) == 0 {
			t.Errorf("%s must be required and replace the resource", name)
		}
	}
	for _, name := range []string{"id", "assigned_by", "assigned_at"} {
		if a := sch.Attributes[name]; !a.IsComputed() || a.IsOptional() {
			t.Errorf("%s must be Computed and not Optional", name)
		}
	}
	for _, name := range []string{"org", "org_id", "authority"} {
		if _, ok := sch.Attributes[name]; ok {
			t.Errorf("%s must not exist: the org and the authority are the credential's", name)
		}
	}
}

func TestAuthorizationRelationshipValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &authorizationRelationshipResource{}
	sch, obj := relationshipSchema(t, r)
	str := func(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	cases := []struct {
		name    string
		kind    any
		ref     any
		wantErr bool
	}{
		{"member with ref", "member", "u1", false},
		{"team with ref", "team", "t1", false},
		{"org-guests without ref", "org-guests", nil, false},
		{"org-guests refuses ref", "org-guests", "u1", true},
		{"member needs ref", "member", nil, true},
		{"team needs ref", "team", nil, true},
		{"member refuses an empty ref", "member", "", true},
		{"team refuses a blank ref", "team", "  ", true},
		{"unknown kind", "group", "g1", true},
		{"unknown kind value is deferred", tftypes.UnknownValue, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			attrs := map[string]tftypes.Value{}
			for name, typ := range obj.AttributeTypes {
				attrs[name] = tftypes.NewValue(typ, nil)
			}
			attrs["subject"] = tftypes.NewValue(obj.AttributeTypes["subject"], map[string]tftypes.Value{
				"kind": str(c.kind), "ref": str(c.ref),
			})
			resp := resource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(obj, attrs)}}, &resp)
			if resp.Diagnostics.HasError() != c.wantErr {
				t.Errorf("errors = %v, want error %v", resp.Diagnostics, c.wantErr)
			}
		})
	}
}
