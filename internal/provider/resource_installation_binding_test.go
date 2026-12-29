// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const installationBindingsRoute = "/authorization-api/platform/installation-bindings"

// gatewayInstallationServer is the authorization-api's installation-binding door
// behind the gateway. live is the bindings it holds, keyed `<role>/<subject>`.
// lastOwner makes an unbind answer 409 INSTALLATION_LAST_OWNER.
func gatewayInstallationServer(t *testing.T, live map[string]map[string]any, lastOwner bool) *fakeKindServer {
	t.Helper()
	return newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		switch {
		case c.Method == http.MethodPut && c.Path == installationBindingsRoute:
			key := c.Body["role"].(string) + "/" + c.Body["subject"].(string)
			if b, ok := live[key]; ok {
				writeData(w, map[string]any{"binding": b, "written": false})
				return
			}
			b := map[string]any{
				"id": "b-1", "role": c.Body["role"], "subject": c.Body["subject"], "until": c.Body["until"],
				"createdBy": "user:owner", "createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z",
			}
			live[key] = b
			writeData(w, map[string]any{"binding": b, "written": true})
		case c.Method == http.MethodGet && c.Path == installationBindingsRoute:
			items := []any{}
			for _, b := range live {
				items = append(items, b)
			}
			writeData(w, map[string]any{"bindings": items, "viewerMayDecide": true, "pending": []any{}})
		case c.Method == http.MethodPost && c.Path == installationBindingsRoute+"/unbind":
			if lastOwner {
				writeAPIError(w, http.StatusConflict, "INSTALLATION_LAST_OWNER", "the last durable Installation Owner cannot be unbound")
				return
			}
			key := c.Body["role"].(string) + "/" + c.Body["subject"].(string)
			b, ok := live[key]
			delete(live, key)
			if !ok {
				writeData(w, map[string]any{"binding": nil, "ended": false})
				return
			}
			writeData(w, map[string]any{"binding": b, "ended": true})
		default:
			http.NotFound(w, nil)
		}
	})
}

func newInstallationBindingResource(srv *fakeKindServer) *installationBindingResource {
	// An org is set on purpose: the door must still get no org header.
	c := client.New("http://control-plane.invalid", "org-1", "tok", srv.Client())
	return &installationBindingResource{client: c.WithAPIBaseURL(srv.URL)}
}

func installationBindingPlan(role, subject, until string) installationBindingModel {
	m := installationBindingModel{
		ID:        types.StringUnknown(),
		Role:      types.StringValue(role),
		Subject:   types.StringValue(subject),
		Until:     types.StringNull(),
		BindingID: types.StringUnknown(),
		CreatedBy: types.StringUnknown(),
		CreatedAt: types.StringUnknown(),
	}
	if until != "" {
		m.Until = types.StringValue(until)
	}
	return m
}

func createInstallationBinding(t *testing.T, r *installationBindingResource, plan installationBindingModel) resource.CreateResponse {
	t.Helper()
	sch := schemaOf(t, r)
	resp := resource.CreateResponse{State: stateFrom(t, sch, installationBindingPlan("", "", ""))}
	r.Create(context.Background(), resource.CreateRequest{
		Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw},
	}, &resp)
	return resp
}

func TestInstallationBindingSchemaShape(t *testing.T) {
	sch := schemaOf(t, NewInstallationBindingResource())
	for _, name := range []string{"id", "role", "subject", "until", "binding_id", "created_by", "created_at"} {
		if _, ok := sch.Attributes[name]; !ok {
			t.Errorf("schema is missing %s", name)
		}
	}
	if !sch.Attributes["subject"].IsRequired() || !sch.Attributes["role"].IsOptional() || !sch.Attributes["role"].IsComputed() {
		t.Error("subject must be required; role optional and computed (default installation_owner)")
	}
}

func TestInstallationBindingCreateReadDelete(t *testing.T) {
	ctx := context.Background()
	live := map[string]map[string]any{}
	srv := gatewayInstallationServer(t, live, false)
	r := newInstallationBindingResource(srv)

	created := createInstallationBinding(t, r, installationBindingPlan("installation_admin", "user:u-2", "2027-01-01T00:00:00+01:00"))
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	if created.Diagnostics.WarningsCount() != 0 {
		t.Errorf("a fresh bind must not warn: %v", created.Diagnostics)
	}
	var got installationBindingModel
	created.State.Get(ctx, &got)
	if got.ID.ValueString() != "installation_admin/user:u-2" || got.BindingID.ValueString() != "b-1" ||
		got.CreatedBy.ValueString() != "user:owner" || got.Until.ValueString() != "2027-01-01T00:00:00+01:00" {
		t.Fatalf("created = %+v", got)
	}
	puts := srv.called(http.MethodPut)
	if len(puts) != 1 || puts[0].Body["role"] != "installation_admin" || puts[0].Body["subject"] != "user:u-2" ||
		puts[0].Body["until"] != "2027-01-01T00:00:00+01:00" {
		t.Fatalf("puts = %+v", puts)
	}

	// The door answers the same instant in its own form: the declared one stays.
	live["installation_admin/user:u-2"]["until"] = "2026-12-31T23:00:00Z"
	read := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &read)
	if read.Diagnostics.HasError() || read.State.Raw.IsNull() {
		t.Fatalf("read: %v", read.Diagnostics)
	}
	var after installationBindingModel
	read.State.Get(ctx, &after)
	if after.Until.ValueString() != "2027-01-01T00:00:00+01:00" {
		t.Errorf("until = %q, want the declared form kept", after.Until.ValueString())
	}

	del := resource.DeleteResponse{State: created.State}
	r.Delete(ctx, resource.DeleteRequest{State: created.State}, &del)
	if del.Diagnostics.HasError() || len(live) != 0 {
		t.Fatalf("delete: %v, live = %v", del.Diagnostics, live)
	}
	posts := srv.called(http.MethodPost)
	if len(posts) != 1 || posts[0].Path != installationBindingsRoute+"/unbind" ||
		posts[0].Body["role"] != "installation_admin" || posts[0].Body["subject"] != "user:u-2" {
		t.Fatalf("posts = %+v", posts)
	}

	// Gone from the door: a read removes the resource from state.
	gone := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &gone)
	if gone.Diagnostics.HasError() || !gone.State.Raw.IsNull() {
		t.Fatalf("a binding that is gone must leave state: %v", gone.Diagnostics)
	}

	// Unbinding what is no longer live is done.
	again := resource.DeleteResponse{State: created.State}
	r.Delete(ctx, resource.DeleteRequest{State: created.State}, &again)
	if again.Diagnostics.HasError() {
		t.Errorf("unbinding a gone binding: %v", again.Diagnostics)
	}
}

// A second apply of the same terms is the door's idempotent answer
// (written:false): success with a warning, the same state.
func TestInstallationBindingCreateAdoptsAStandingBinding(t *testing.T) {
	ctx := context.Background()
	live := map[string]map[string]any{}
	srv := gatewayInstallationServer(t, live, false)
	r := newInstallationBindingResource(srv)
	plan := installationBindingPlan("installation_owner", "user:u-1", "")

	first := createInstallationBinding(t, r, plan)
	if first.Diagnostics.HasError() {
		t.Fatalf("create: %v", first.Diagnostics)
	}
	second := createInstallationBinding(t, r, plan)
	if second.Diagnostics.HasError() {
		t.Fatalf("second create must converge: %v", second.Diagnostics)
	}
	if second.Diagnostics.WarningsCount() != 1 ||
		!strings.Contains(second.Diagnostics.Warnings()[0].Detail(), "unbinds it") {
		t.Errorf("want one warning that destroy unbinds: %v", second.Diagnostics)
	}
	var a, b installationBindingModel
	first.State.Get(ctx, &a)
	second.State.Get(ctx, &b)
	if a != b {
		t.Errorf("states differ: %+v vs %+v", a, b)
	}
	if len(live) != 1 {
		t.Errorf("live = %v, want the one binding", live)
	}
}

func TestInstallationBindingRefusalIsSurfacedAsSent(t *testing.T) {
	srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
		writeAPIError(w, http.StatusForbidden, "INSTALLATION_AUTHORITY_OWN_PERSON_REQUIRED", "only a person's own token may decide")
	})
	resp := createInstallationBinding(t, newInstallationBindingResource(srv), installationBindingPlan("installation_owner", "user:u-1", ""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a refused bind must be an error")
	}
	d := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(d, "INSTALLATION_AUTHORITY_OWN_PERSON_REQUIRED") || !strings.Contains(d, "403") {
		t.Errorf("detail = %q", d)
	}
}

func TestInstallationBindingDeleteOfTheLastOwnerKeepsState(t *testing.T) {
	live := map[string]map[string]any{}
	srv := gatewayInstallationServer(t, live, true)
	r := newInstallationBindingResource(srv)
	created := createInstallationBinding(t, r, installationBindingPlan("installation_owner", "user:u-1", ""))
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	del := resource.DeleteResponse{State: created.State}
	r.Delete(context.Background(), resource.DeleteRequest{State: created.State}, &del)
	if !del.Diagnostics.HasError() {
		t.Fatal("unbinding the last owner must be an error")
	}
	d := del.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(d, "add another xema_installation_binding") || !strings.Contains(d, "INSTALLATION_LAST_OWNER") {
		t.Errorf("detail = %q", d)
	}
	if del.State.Raw.IsNull() {
		t.Error("a refused delete must keep the resource in state")
	}
}

func TestInstallationBindingSendsNoOrgHeader(t *testing.T) {
	var sawOrg bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, has := r.Header["X-Xema-Org-Id"]
		sawOrg = sawOrg || has
		writeData(w, map[string]any{"bindings": []any{}, "viewerMayDecide": true})
	}))
	t.Cleanup(srv.Close)
	c := client.New("http://control-plane.invalid", "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)
	r := &installationBindingResource{client: c}
	st := stateFrom(t, schemaOf(t, r), installationBindingPlan("installation_owner", "user:u-1", ""))
	read := resource.ReadResponse{State: st}
	r.Read(context.Background(), resource.ReadRequest{State: st}, &read)
	if read.Diagnostics.HasError() {
		t.Fatalf("read: %v", read.Diagnostics)
	}
	if sawOrg {
		t.Error("the installation door must get no X-Xema-Org-Id")
	}
}

func TestInstallationBindingImportParsesRoleAndSubject(t *testing.T) {
	ctx := context.Background()
	live := map[string]map[string]any{}
	srv := gatewayInstallationServer(t, live, false)
	r := newInstallationBindingResource(srv)
	created := createInstallationBinding(t, r, installationBindingPlan("installation_owner", "user:u-1", ""))
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	var want installationBindingModel
	created.State.Get(ctx, &want)

	sch := schemaOf(t, r)
	null := installationBindingModel{
		ID: types.StringNull(), Role: types.StringNull(), Subject: types.StringNull(), Until: types.StringNull(),
		BindingID: types.StringNull(), CreatedBy: types.StringNull(), CreatedAt: types.StringNull(),
	}
	imp := resource.ImportStateResponse{State: stateFrom(t, sch, null)}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "installation_owner/user:u-1"}, &imp)
	if imp.Diagnostics.HasError() {
		t.Fatalf("import: %v", imp.Diagnostics)
	}
	read := resource.ReadResponse{State: imp.State}
	r.Read(ctx, resource.ReadRequest{State: imp.State}, &read)
	if read.Diagnostics.HasError() || read.State.Raw.IsNull() {
		t.Fatalf("read after import: %v", read.Diagnostics)
	}
	var got installationBindingModel
	read.State.Get(ctx, &got)
	if got != want {
		t.Errorf("imported = %+v\n   created = %+v", got, want)
	}

	for _, bad := range []string{"user:u-1", "owner/user:u-1", "installation_owner/", "installation_owner/u-1"} {
		resp := resource.ImportStateResponse{State: stateFrom(t, sch, null)}
		r.ImportState(ctx, resource.ImportStateRequest{ID: bad}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("import id %q must be refused", bad)
		}
	}
}

func TestInstallationBindingValidators(t *testing.T) {
	check := func(v validator.String, in string) bool {
		var resp validator.StringResponse
		v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(in)}, &resp)
		return !resp.Diagnostics.HasError()
	}
	subject := installationSubjectValidator{}
	if !check(subject, "user:x") {
		t.Error("user:x must be accepted")
	}
	for _, bad := range []string{"x", "user:", "email:a@b"} {
		if check(subject, bad) {
			t.Errorf("subject %q must be refused", bad)
		}
	}
	roles := stringOneOfValidator{allowed: installationBindingRoles}
	if !check(roles, "installation_owner") || !check(roles, "installation_admin") || check(roles, "owner") {
		t.Error("role must accept installation_owner and installation_admin only")
	}
	if !check(rfc3339Validator{}, "2027-01-01T00:00:00Z") || check(rfc3339Validator{}, "2027-01-01") {
		t.Error("until must be an RFC 3339 timestamp")
	}
}

// The door is installation-scoped: the resource configures without an org.
func TestInstallationBindingConfiguresInOperatorMode(t *testing.T) {
	srv := gatewayInstallationServer(t, map[string]map[string]any{}, false)
	t.Setenv(envAPIBaseURL, srv.URL)
	cfg := configureProvider(t, "https://control-plane.invalid", noOrg)
	if cfg.Diagnostics.HasError() {
		t.Fatalf("configure: %v", cfg.Diagnostics)
	}
	r := &installationBindingResource{}
	var resp resource.ConfigureResponse
	r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: cfg.ResourceData}, &resp)
	if resp.Diagnostics.HasError() || r.client == nil {
		t.Fatalf("resource configure: %v", resp.Diagnostics)
	}
}

// The same instant written another way is no replacement and no door call: a
// replace is unbind and bind, which the door refuses on the only durable Owner.
func TestInstallationBindingUntilSameInstantIsNoReplace(t *testing.T) {
	ctx := context.Background()
	srv := gatewayInstallationServer(t, map[string]map[string]any{}, false)
	r := newInstallationBindingResource(srv)
	sch := schemaOf(t, r)

	base := installationBindingPlan("installation_owner", "user:u-1", "2027-01-01T00:00:00Z")
	base.ID = types.StringValue("installation_owner/user:u-1")
	base.BindingID, base.CreatedBy, base.CreatedAt = types.StringValue("b-1"), types.StringValue("user:o"), types.StringValue("2026-01-01T00:00:00Z")
	replaces := func(planUntil types.String) bool {
		planned := base
		planned.Until = planUntil
		req := planmodifier.StringRequest{
			State:       stateFrom(t, sch, base),
			Plan:        tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, planned).Raw},
			StateValue:  base.Until,
			PlanValue:   planUntil,
			ConfigValue: planUntil,
		}
		resp := planmodifier.StringResponse{PlanValue: planUntil}
		untilReplaceIf().PlanModifyString(ctx, req, &resp)
		return resp.RequiresReplace
	}
	if replaces(types.StringValue("2027-01-01T01:00:00+01:00")) {
		t.Error("the same instant in another offset must plan no replacement")
	}
	if !replaces(types.StringValue("2027-01-02T00:00:00Z")) || !replaces(types.StringNull()) {
		t.Error("another instant, or unset against set, must replace")
	}

	// Update is the plan to state copy and calls no door route.
	state := base
	plan := state
	plan.Until = types.StringValue("2027-01-01T01:00:00+01:00")
	resp := resource.UpdateResponse{State: stateFrom(t, sch, state)}
	r.Update(ctx, resource.UpdateRequest{
		Plan:  tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw},
		State: stateFrom(t, sch, state),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	var got installationBindingModel
	resp.State.Get(ctx, &got)
	if got.Until.ValueString() != "2027-01-01T01:00:00+01:00" {
		t.Errorf("until = %q, want the configured form", got.Until.ValueString())
	}
	if n := len(srv.called(http.MethodPut)) + len(srv.called(http.MethodPost)) + len(srv.called(http.MethodGet)); n != 0 {
		t.Errorf("update called the door %d times", n)
	}
}
