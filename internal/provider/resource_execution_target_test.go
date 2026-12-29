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
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const placesRoute = "/biome-host-api/execution-targets"

// placesServer is the places routes of biome-host-api behind the gateway. rows
// are the places it holds by slug; runner is the observed state of the one
// runner of every place (empty for none); inUse makes a retire refuse.
type placesServer struct {
	rows   map[string]map[string]any
	runner string
	inUse  bool
}

func (s *placesServer) start(t *testing.T) *fakeKindServer {
	t.Helper()
	page := func(w http.ResponseWriter, items []any, next string) {
		writeJSON(w, map[string]any{"data": items, "pagination": map[string]any{"hasMore": next != "", "nextCursor": next}})
	}
	return newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		slug, action, _ := strings.Cut(strings.TrimPrefix(c.Path, placesRoute+"/"), "/")
		switch {
		case c.Method == http.MethodGet && c.Path == placesRoute:
			items := []any{}
			for _, row := range s.rows {
				items = append(items, row)
			}
			page(w, items, "")
		case c.Method == http.MethodGet && strings.HasSuffix(c.Path, "/enrollments"):
			items := []any{}
			if s.runner != "" {
				items = append(items, map[string]any{"id": "en-1", "observedState": s.runner})
			}
			page(w, items, "")
		case c.Method == http.MethodPost && c.Path == placesRoute:
			key := c.Body["slug"].(string)
			if _, ok := s.rows[key]; ok {
				writeAPIError(w, http.StatusConflict, "EXECUTION_TARGET_ALREADY_EXISTS", "the slug is taken")
				return
			}
			row := map[string]any{"id": "t-1", "status": "provisioning", "isDefault": false}
			for k, v := range c.Body {
				row[k] = v
			}
			s.rows[key] = row
			writeData(w, row)
		case c.Method == http.MethodPatch:
			row := s.rows[slug]
			for k, v := range c.Body {
				row[k] = v
			}
			writeData(w, row)
		case c.Method == http.MethodPost && action == "retire":
			if s.inUse {
				w.WriteHeader(http.StatusConflict)
				writeJSON(w, map[string]any{
					"code": "EXECUTION_TARGET_IN_USE", "message": "1 runner uses it", "total": 3,
					"inUse": []any{map[string]any{"kind": "runner", "id": "en-1", "name": "box", "state": "active"}},
				})
				return
			}
			s.rows[slug]["status"] = "revoked"
			writeData(w, s.rows[slug])
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func placeRow(status string) map[string]any {
	return map[string]any{
		"id": "t-1", "slug": "build", "displayName": "Build", "ownerSpaceKind": "org", "isolation": "container",
		"locality": "cloud", "minTrustTier": "untrusted", "maxTrustTier": "trusted",
		"allowedLocalities": []any{"cloud"}, "labels": map[string]any{}, "status": status, "isDefault": false,
		"operatorKind": "organization_external", "credentialDelivery": "one_time_exchange",
	}
}

func placePlan() executionTargetModel {
	unknown := types.StringUnknown()
	return executionTargetModel{
		ID: unknown, Slug: types.StringValue("build"), DisplayName: types.StringValue("Build"),
		Isolation: types.StringValue("container"), Locality: types.StringValue("cloud"),
		MinTrustTier: types.StringValue("untrusted"), MaxTrustTier: types.StringValue("trusted"),
		AllowedLocalities:     types.SetValueMust(types.StringType, strList("cloud").Elements()),
		Labels:                types.MapValueMust(types.StringType, nil),
		MaxDataClassification: types.StringNull(), IsDefault: types.BoolUnknown(), Draining: types.BoolValue(false),
		Status: unknown, OwnerSpaceKind: unknown, OperatorKind: unknown, CredentialDelivery: unknown,
	}
}

func newPlaces(t *testing.T, s *placesServer, org string) (*executionTargetResource, *fakeKindServer) {
	t.Helper()
	srv := s.start(t)
	return &executionTargetResource{client: client.New(srv.URL, org, "tok", srv.Client()).WithAPIBaseURL(srv.URL)}, srv
}

func createPlace(t *testing.T, r *executionTargetResource, plan executionTargetModel) resource.CreateResponse {
	t.Helper()
	ctx := context.Background()
	sch := schemaOf(t, r)
	obj := sch.Type().TerraformType(ctx).(tftypes.Object)
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw}}, &resp)
	return resp
}

func placeState(t *testing.T, state tfsdk.State) executionTargetModel {
	t.Helper()
	var m executionTargetModel
	if diags := state.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	return m
}

func TestExecutionTargetCreateStatesWhoOperatesIt(t *testing.T) {
	s := &placesServer{rows: map[string]map[string]any{}}
	r, srv := newPlaces(t, s, "org-1")
	resp := createPlace(t, r, placePlan())
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	body := srv.called(http.MethodPost)[0].Body
	if body["operatorKind"] != "organization_external" || body["credentialDelivery"] != "one_time_exchange" ||
		body["ownerSpaceKind"] != "org" {
		t.Fatalf("body = %v", body)
	}
	if _, sent := body["isDefault"]; sent {
		t.Error("an undeclared is_default must not be sent")
	}
	if _, sent := body["maxDataClassification"]; sent {
		t.Error("an undeclared maximum must not be sent")
	}
	got := placeState(t, resp.State)
	if got.Status.ValueString() != "provisioning" || got.OperatorKind.ValueString() != "organization_external" {
		t.Fatalf("state = %+v", got)
	}
}

func TestExecutionTargetCreateTakesBackARetiredPlaceOnly(t *testing.T) {
	cases := []struct {
		name, status, operator, runner string
		wantStatus, wantError          string
	}{
		{name: "retired", status: "revoked", operator: "organization_external", wantStatus: "provisioning"},
		{name: "drained with a runner", status: "draining", operator: "organization_external", runner: "active", wantStatus: "active"},
		{name: "in service", status: "active", operator: "organization_external", wantError: "import"},
		{name: "operated otherwise", status: "revoked", operator: "platform_external", wantError: "choose a new slug"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := placeRow(tc.status)
			row["operatorKind"] = tc.operator
			s := &placesServer{rows: map[string]map[string]any{"build": row}, runner: tc.runner}
			r, srv := newPlaces(t, s, "org-1")
			resp := createPlace(t, r, placePlan())
			if tc.wantError != "" {
				if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), tc.wantError) {
					t.Fatalf("diagnostics = %v", resp.Diagnostics)
				}
				if len(srv.called(http.MethodPatch)) != 0 {
					t.Fatal("a refused take-back must change nothing")
				}
				return
			}
			if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 {
				t.Fatalf("diagnostics = %v", resp.Diagnostics)
			}
			if got := placeState(t, resp.State).Status.ValueString(); got != tc.wantStatus {
				t.Fatalf("status = %s, want %s", got, tc.wantStatus)
			}
		})
	}
}

func TestExecutionTargetReadAndImportAreStable(t *testing.T) {
	ctx := context.Background()
	row := placeRow("active")
	row["operatorKind"] = "platform_managed"
	s := &placesServer{rows: map[string]map[string]any{"build": row}}
	r, _ := newPlaces(t, s, "org-1")
	sch := schemaOf(t, r)
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "build"}, &imported)

	first := resource.ReadResponse{State: imported.State}
	r.Read(ctx, resource.ReadRequest{State: imported.State}, &first)
	if first.Diagnostics.HasError() {
		t.Fatalf("read: %v", first.Diagnostics)
	}
	got := placeState(t, first.State)
	if got.OperatorKind.ValueString() != "platform_managed" || got.Draining.ValueBool() || !got.MaxDataClassification.IsNull() {
		t.Fatalf("state = %+v", got)
	}
	second := resource.ReadResponse{State: first.State}
	r.Read(ctx, resource.ReadRequest{State: first.State}, &second)
	if !second.State.Raw.Equal(first.State.Raw) {
		t.Fatal("a second read changed the state")
	}

	row["status"] = "revoked"
	gone := resource.ReadResponse{State: first.State}
	r.Read(ctx, resource.ReadRequest{State: first.State}, &gone)
	if !gone.State.Raw.IsNull() {
		t.Fatal("a retired place must leave the state")
	}
}

func TestExecutionTargetUpdateSendsOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	s := &placesServer{rows: map[string]map[string]any{"build": placeRow("draining")}, runner: "active"}
	r, srv := newPlaces(t, s, "org-1")
	sch := schemaOf(t, r)
	state := placePlan()
	state.apply(&client.ExecutionTarget{
		ID: "t-1", Slug: "build", DisplayName: "Build", OwnerSpaceKind: "org", Isolation: "container", Locality: "cloud",
		MinTrustTier: "untrusted", MaxTrustTier: "trusted", AllowedLocalities: []string{"cloud"}, Status: "draining",
	})
	plan := state
	plan.Draining = types.BoolValue(false)
	plan.IsDefault = types.BoolUnknown()
	resp := resource.UpdateResponse{State: stateFrom(t, sch, state)}
	r.Update(ctx, resource.UpdateRequest{
		Plan:  tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw},
		State: stateFrom(t, sch, state),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	body := srv.called(http.MethodPatch)[0].Body
	if len(body) != 1 || body["status"] != "active" {
		t.Fatalf("body = %v", body)
	}
}

func TestExecutionTargetDeleteRetiresAndKeepsAPlaceInUse(t *testing.T) {
	ctx := context.Background()
	for _, inUse := range []bool{true, false} {
		s := &placesServer{rows: map[string]map[string]any{"build": placeRow("active")}, inUse: inUse}
		r, srv := newPlaces(t, s, "org-1")
		state := placePlan()
		state.ID, state.Status, state.OwnerSpaceKind = types.StringValue("t-1"), types.StringValue("active"), types.StringValue("org")
		resp := resource.DeleteResponse{}
		r.Delete(ctx, resource.DeleteRequest{State: stateFrom(t, schemaOf(t, r), state)}, &resp)
		if len(srv.called(http.MethodPatch)) != 0 {
			t.Fatal("destroy must never change the status")
		}
		if !inUse {
			if resp.Diagnostics.HasError() || s.rows["build"]["status"] != "revoked" {
				t.Fatalf("delete: %v", resp.Diagnostics)
			}
			continue
		}
		if !resp.Diagnostics.HasError() {
			t.Fatal("a place in use must be refused")
		}
		detail := resp.Diagnostics.Errors()[0].Detail()
		if !strings.Contains(detail, "runner en-1 (box): active") || !strings.Contains(detail, "and 2 more") {
			t.Fatalf("detail = %s", detail)
		}
	}
}

func TestExecutionTargetDeleteOnAServiceWithoutTheRouteKeepsThePlace(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			writeJSON(w, map[string]any{"data": []any{placeRow("active")}, "pagination": map[string]any{"hasMore": false}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	r := &executionTargetResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	state := placePlan()
	state.ID, state.Status, state.OwnerSpaceKind = types.StringValue("t-1"), types.StringValue("active"), types.StringValue("org")
	resp := resource.DeleteResponse{}
	r.Delete(ctx, resource.DeleteRequest{State: stateFrom(t, schemaOf(t, r), state)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a missing route must not count as retired")
	}
}

func TestExecutionTargetRefusesAPlatformPlace(t *testing.T) {
	s := &placesServer{rows: map[string]map[string]any{}}
	r, srv := newPlaces(t, s, "")
	resp := createPlace(t, r, placePlan())
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != platformPlacesSummary {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
	if len(srv.called(http.MethodPost)) != 0 {
		t.Fatal("nothing may be sent without an organization")
	}
}
