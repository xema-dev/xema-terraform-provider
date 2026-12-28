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
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// projectServer fakes the control-plane `project` kind with the
// project-registry semantics a keyed create has: get-or-create on the key, the
// existing project answered unchanged.
type projectServer struct {
	*httptest.Server
	mu      sync.Mutex
	held    map[string]map[string]any // id -> {"managedKey", "spec"}
	posts   []map[string]any
	puts    []map[string]any
	deletes int
	lists   int
	next    int
	// failReads makes every read of one project answer 403.
	failReads bool
}

func fakeProjectControlPlane(t *testing.T) *projectServer {
	t.Helper()
	fake := &projectServer{held: map[string]map[string]any{}}
	const base = "/control-plane/resources/project"
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		var body struct {
			Spec map[string]any `json:"spec"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		view := func(id string) map[string]any {
			p := fake.held[id]
			return map[string]any{"kind": "project", "physicalId": id, "managedKey": p["managedKey"], "spec": p["spec"]}
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base:
			fake.lists++
			items := []map[string]any{}
			for id, p := range fake.held {
				if p["managedKey"] == r.URL.Query().Get("managedKey") {
					items = append(items, view(id))
				}
			}
			writeData(w, items)
		case r.Method == http.MethodPost && r.URL.Path == base:
			fake.posts = append(fake.posts, body.Spec)
			key, _ := body.Spec["managedKey"].(string)
			for id, p := range fake.held {
				if key != "" && p["managedKey"] == key {
					writeData(w, map[string]any{"kind": "project", "physicalId": id, "managedKey": key})
					return
				}
			}
			fake.next++
			id := fmt.Sprintf("p-%d", fake.next)
			spec := map[string]any{"name": body.Spec["name"], "description": body.Spec["description"]}
			var mk any
			if key != "" {
				mk = key
			}
			fake.held[id] = map[string]any{"managedKey": mk, "spec": spec}
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "project", "physicalId": id, "managedKey": mk})
		case strings.HasPrefix(r.URL.Path, base+"/"):
			id := strings.TrimPrefix(r.URL.Path, base+"/")
			if _, ok := fake.held[id]; !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "NOT_FOUND", "message": "gone"})
				return
			}
			switch r.Method {
			case http.MethodGet:
				if fake.failReads {
					w.WriteHeader(http.StatusForbidden)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": "FORBIDDEN", "message": "no"})
					return
				}
				writeData(w, view(id))
			case http.MethodPut:
				fake.puts = append(fake.puts, body.Spec)
				fake.held[id]["spec"] = map[string]any{"name": body.Spec["name"], "description": body.Spec["description"]}
				writeData(w, view(id))
			case http.MethodDelete:
				fake.deletes++
				delete(fake.held, id)
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func projectResourceSchema(t *testing.T, r *projectResource) (schema.Schema, tftypes.Object) {
	t.Helper()
	ctx := context.Background()
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	if sr.Diagnostics.HasError() {
		t.Fatalf("schema: %v", sr.Diagnostics)
	}
	return sr.Schema, sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
}

// projectPlan builds a create plan: id unknown, managed_key and description
// unknown when not configured (they are optional and computed).
func projectPlan(obj tftypes.Object, name, key, description string) tftypes.Value {
	orUnknown := func(v string) tftypes.Value {
		if v == "" {
			return tfUnknown()
		}
		return tfStr(v)
	}
	return tftypes.NewValue(obj, map[string]tftypes.Value{
		"id": tfUnknown(), "name": tfStr(name), "managed_key": orUnknown(key), "description": orUnknown(description), "adopted": tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue),
	})
}

func createProject(t *testing.T, fake *projectServer, name, key, description string) (*projectResource, resource.CreateResponse) {
	t.Helper()
	r := &projectResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	sch, obj := projectResourceSchema(t, r)
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: projectPlan(obj, name, key, description)}}, &resp)
	return r, resp
}

func projectState(t *testing.T, state tfsdk.State) projectModel {
	t.Helper()
	var got projectModel
	if diags := state.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	return got
}

func TestProjectCreateWithManagedKeySendsItAndStoresIt(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	_, resp := createProject(t, fake, "GIM", "forge:gim", "Grid incidents")
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if len(fake.posts) != 1 || fake.posts[0]["managedKey"] != "forge:gim" || fake.posts[0]["name"] != "GIM" {
		t.Fatalf("posts = %v", fake.posts)
	}
	if len(fake.puts) != 0 {
		t.Errorf("a fresh keyed create updates nothing, puts = %v", fake.puts)
	}
	got := projectState(t, resp.State)
	if got.ID.ValueString() != "p-1" || got.ManagedKey.ValueString() != "forge:gim" || got.Name.ValueString() != "GIM" || got.Description.ValueString() != "Grid incidents" {
		t.Fatalf("state = %+v", got)
	}
}

func TestProjectCreateWithoutManagedKeyLeavesItNull(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	_, resp := createProject(t, fake, "demo", "", "")
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if _, sent := fake.posts[0]["managedKey"]; sent {
		t.Errorf("a keyless create sends no managedKey: %v", fake.posts[0])
	}
	got := projectState(t, resp.State)
	if !got.ManagedKey.IsNull() || !got.Description.IsNull() {
		t.Fatalf("state = %+v", got)
	}
}

func TestProjectCreateAdoptsTheProjectThatHoldsTheKey(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	fake.held["p-7"] = map[string]any{"managedKey": "forge:clinicpulse", "spec": map[string]any{"name": "old", "description": "old"}}
	_, resp := createProject(t, fake, "ClinicPulse", "forge:clinicpulse", "Clinic demo")
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if resp.Diagnostics.WarningsCount() != 1 || !strings.Contains(resp.Diagnostics[0].Detail(), "leave the project in place") {
		t.Errorf("want one adoption warning saying destroy leaves the project, got %v", resp.Diagnostics)
	}
	if !projectState(t, resp.State).Adopted.ValueBool() {
		t.Errorf("an adopted project is recorded as adopted")
	}
	if len(fake.puts) != 1 || fake.puts[0]["name"] != "ClinicPulse" || fake.puts[0]["description"] != "Clinic demo" {
		t.Fatalf("puts = %v", fake.puts)
	}
	if _, sent := fake.puts[0]["managedKey"]; sent {
		t.Errorf("an update never re-sends the key: %v", fake.puts[0])
	}
	got := projectState(t, resp.State)
	if got.ID.ValueString() != "p-7" || got.Name.ValueString() != "ClinicPulse" || got.ManagedKey.ValueString() != "forge:clinicpulse" {
		t.Fatalf("state = %+v", got)
	}
}

func TestProjectCreateAdoptedKeepsTheIDWhenTheReadFails(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	fake.held["p-7"] = map[string]any{"managedKey": "forge:clinicpulse", "spec": map[string]any{"name": "old", "description": "old"}}
	fake.failReads = true
	r, resp := createProject(t, fake, "ClinicPulse", "forge:clinicpulse", "Clinic demo")
	if !resp.Diagnostics.HasError() {
		t.Fatal("the failed read was not reported")
	}
	got := projectState(t, resp.State)
	if got.ID.ValueString() != "p-7" || !got.Adopted.ValueBool() {
		t.Fatalf("state = %v / adopted %v", got.ID, got.Adopted)
	}
	// The next apply destroys the tainted resource, which leaves the project.
	if deleted := deleteProject(t, r, resp.State); deleted.Diagnostics.HasError() || fake.deletes != 0 {
		t.Fatalf("an adopted project is never deleted: deletes=%d %v", fake.deletes, deleted.Diagnostics)
	}
}

func TestProjectCreateReplayOfTheSameKeyIsStable(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	fake.held["p-3"] = map[string]any{"managedKey": "forge:field-reporting", "spec": map[string]any{"name": "Field reporting"}}
	_, resp := createProject(t, fake, "Field reporting", "forge:field-reporting", "")
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("a replay is still an adoption and warns once, diags = %v", resp.Diagnostics)
	}
	if len(fake.puts) != 0 || projectState(t, resp.State).ID.ValueString() != "p-3" || !projectState(t, resp.State).Adopted.ValueBool() {
		t.Fatalf("puts = %v state = %+v", fake.puts, projectState(t, resp.State))
	}
}

func TestProjectCreateRefusedIsShownAndStoresNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "PROJECT_MANAGED_KEY_WORKLOAD_REQUIRED", "message": "workload required"})
	}))
	t.Cleanup(srv.Close)
	r := &projectResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	sch, obj := projectResourceSchema(t, r)
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: projectPlan(obj, "GIM", "forge:gim", "")}}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), "PROJECT_MANAGED_KEY_WORKLOAD_REQUIRED") {
		t.Fatalf("want the refusal code shown, got %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("a refused create stores no state")
	}
}

func TestProjectReadUpdateDeleteKeepTheKey(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	r, created := createProject(t, fake, "GIM", "forge:gim", "")
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	sch, obj := projectResourceSchema(t, r)
	ctx := context.Background()

	// Import: the passthrough id alone reads back the key.
	imported := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, map[string]tftypes.Value{
		"id": tfStr("p-1"), "name": tftypes.NewValue(tftypes.String, nil),
		"managed_key": tftypes.NewValue(tftypes.String, nil), "description": tftypes.NewValue(tftypes.String, nil),
		"adopted": tftypes.NewValue(tftypes.Bool, true),
	})}
	readResp := resource.ReadResponse{State: imported}
	r.Read(ctx, resource.ReadRequest{State: imported}, &readResp)
	if readResp.Diagnostics.HasError() || projectState(t, readResp.State).ManagedKey.ValueString() != "forge:gim" {
		t.Fatalf("read: %v %+v", readResp.Diagnostics, projectState(t, readResp.State))
	}

	plan := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, map[string]tftypes.Value{
		"id": tfStr("p-1"), "name": tfStr("Grid incidents"), "managed_key": tfStr("forge:gim"), "description": tfStr("renamed"),
		"adopted": tftypes.NewValue(tftypes.Bool, false),
	})}
	updResp := resource.UpdateResponse{State: created.State}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: created.State}, &updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatal(updResp.Diagnostics)
	}
	if _, sent := fake.puts[0]["managedKey"]; sent || fake.puts[0]["name"] != "Grid incidents" {
		t.Fatalf("puts = %v", fake.puts)
	}
	if got := projectState(t, updResp.State); got.ManagedKey.ValueString() != "forge:gim" || got.Description.ValueString() != "renamed" {
		t.Fatalf("state = %+v", got)
	}

	for i := 0; i < 2; i++ {
		delResp := resource.DeleteResponse{State: updResp.State}
		r.Delete(ctx, resource.DeleteRequest{State: updResp.State}, &delResp)
		if delResp.Diagnostics.HasError() {
			t.Fatalf("delete %d: %v", i, delResp.Diagnostics)
		}
	}
	gone := resource.ReadResponse{State: updResp.State}
	r.Read(ctx, resource.ReadRequest{State: updResp.State}, &gone)
	if gone.Diagnostics.HasError() || !gone.State.Raw.IsNull() || fake.deletes != 1 {
		t.Fatalf("after delete: %v deletes=%d", gone.Diagnostics, fake.deletes)
	}
}

func TestProjectManagedKeyReplacesOnlyWhenConfigured(t *testing.T) {
	sch, _ := projectResourceSchema(t, &projectResource{})
	attr, ok := sch.Attributes["managed_key"].(schema.StringAttribute)
	if !ok || !attr.Optional || !attr.Computed || len(attr.PlanModifiers) != 2 {
		t.Fatalf("managed_key = %+v", sch.Attributes["managed_key"])
	}
}

func deleteProject(t *testing.T, r *projectResource, state tfsdk.State) resource.DeleteResponse {
	t.Helper()
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	return resp
}

func TestProjectDestroyLeavesAnAdoptedProjectInPlace(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	fake.held["p-7"] = map[string]any{"managedKey": "forge:clinicpulse", "spec": map[string]any{"name": "ClinicPulse", "description": "Clinic demo"}}
	r, created := createProject(t, fake, "ClinicPulse", "forge:clinicpulse", "Clinic demo")
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	resp := deleteProject(t, r, created.State)
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("want one warning and no error, got %v", resp.Diagnostics)
	}
	if d := resp.Diagnostics[0].Detail(); !strings.Contains(d, "p-7") || !strings.Contains(d, "forge:clinicpulse") {
		t.Errorf("the warning names the project and key: %q", d)
	}
	if fake.deletes != 0 || fake.held["p-7"] == nil {
		t.Fatalf("an adopted project is never deleted: deletes=%d", fake.deletes)
	}
}

func TestProjectDestroyDeletesAProjectItCreated(t *testing.T) {
	for _, key := range []string{"forge:gim", ""} {
		fake := fakeProjectControlPlane(t)
		r, created := createProject(t, fake, "GIM", key, "")
		if created.Diagnostics.HasError() || projectState(t, created.State).Adopted.ValueBool() {
			t.Fatalf("key %q: diags=%v state=%+v", key, created.Diagnostics, projectState(t, created.State))
		}
		resp := deleteProject(t, r, created.State)
		if resp.Diagnostics.HasError() || fake.deletes != 1 || len(fake.held) != 0 {
			t.Fatalf("key %q: diags=%v deletes=%d", key, resp.Diagnostics, fake.deletes)
		}
	}
}

func TestProjectImportCountsAsAdopted(t *testing.T) {
	r := &projectResource{}
	sch, obj := projectResourceSchema(t, r)
	resp := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "p-9"}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if got := projectState(t, resp.State); got.ID.ValueString() != "p-9" || !got.Adopted.ValueBool() {
		t.Fatalf("state = %+v", got)
	}
}

func TestProjectReadFillsAdoptedForStateFromBeforeTheAttribute(t *testing.T) {
	fake := fakeProjectControlPlane(t)
	r, created := createProject(t, fake, "GIM", "forge:gim", "")
	sch, obj := projectResourceSchema(t, r)
	old := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, map[string]tftypes.Value{
		"id": tfStr("p-1"), "name": tfStr("GIM"), "managed_key": tfStr("forge:gim"),
		"description": tftypes.NewValue(tftypes.String, nil), "adopted": tftypes.NewValue(tftypes.Bool, nil),
	})}
	resp := resource.ReadResponse{State: old}
	r.Read(context.Background(), resource.ReadRequest{State: old}, &resp)
	if created.Diagnostics.HasError() || resp.Diagnostics.HasError() || !known(projectState(t, resp.State).Adopted) || projectState(t, resp.State).Adopted.ValueBool() {
		t.Fatalf("diags=%v state=%+v", resp.Diagnostics, projectState(t, resp.State))
	}
}
