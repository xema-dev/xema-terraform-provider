// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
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
		Status: unknown, OwnerSpaceKind: unknown, OperatorKind: unknown, CredentialDelivery: unknown, OrgID: unknown,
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

func TestExecutionTargetCreateNeverTakesATakenSlug(t *testing.T) {
	for status, want := range map[string]string{"revoked": "reopen", "draining": "import", "active": "import"} {
		s := &placesServer{rows: map[string]map[string]any{"build": placeRow(status)}}
		if status == "revoked" {
			want = "turns it on"
		}
		r, srv := newPlaces(t, s, "org-1")
		resp := createPlace(t, r, placePlan())
		if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), want) {
			t.Fatalf("%s: %v", status, resp.Diagnostics)
		}
		if len(srv.called(http.MethodPatch)) != 0 || !resp.State.Raw.IsNull() {
			t.Fatalf("%s: a refused create must change nothing", status)
		}
	}
}

// A revoked place is final: no plan changes it, and a destroy sends nothing.
func TestExecutionTargetRevokedPlaceIsFinal(t *testing.T) {
	ctx := context.Background()
	for _, runner := range []string{"", "active"} {
		s := &placesServer{rows: map[string]map[string]any{"build": placeRow("revoked")}, runner: runner}
		r, srv := newPlaces(t, s, "org-1")
		sch := schemaOf(t, r)
		state := placePlan()
		state.ID, state.Status, state.OwnerSpaceKind = types.StringValue("t-1"), types.StringValue("revoked"), types.StringValue("org")
		state.OrgID = types.StringValue("org-1")
		before := stateFrom(t, sch, state)

		read := resource.ReadResponse{State: before}
		r.Read(ctx, resource.ReadRequest{State: before}, &read)
		if read.Diagnostics.HasError() || read.State.Raw.IsNull() {
			t.Fatalf("read: %v", read.Diagnostics)
		}

		for slug, kept := range map[string]bool{"build": true, "other": false} {
			next := state
			next.Slug, next.Draining, next.DisplayName = types.StringValue(slug), types.BoolValue(true), types.StringValue("New")
			planned := tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, next).Raw}
			resp := resource.ModifyPlanResponse{Plan: planned}
			r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: before, Plan: planned}, &resp)
			warnings := 0
			if kept {
				warnings = 1
			}
			if resp.Diagnostics.HasError() || resp.Plan.Raw.Equal(before.Raw) != kept || resp.Diagnostics.WarningsCount() != warnings {
				t.Fatalf("plan %s: %v", slug, resp.Diagnostics)
			}
		}

		// A plan made before the revoke changes nothing either.
		stale := state
		stale.Status = types.StringValue("active")
		next := stale
		next.Draining = types.BoolValue(true)
		updated := resource.UpdateResponse{State: stateFrom(t, sch, stale)}
		r.Update(ctx, resource.UpdateRequest{
			Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, next).Raw}, State: stateFrom(t, sch, stale),
		}, &updated)
		if !updated.Diagnostics.HasError() {
			t.Fatal("a change to a revoked place must be refused")
		}

		deleted := resource.DeleteResponse{}
		r.Delete(ctx, resource.DeleteRequest{State: before}, &deleted)
		if deleted.Diagnostics.HasError() || len(srv.called(http.MethodPatch))+len(srv.called(http.MethodPost)) != 0 {
			t.Fatalf("delete: %v", deleted.Diagnostics)
		}
	}
}

// Core takes a planned value of max_data_classification only when it is the
// configuration's, or the prior one with both set.
func TestExecutionTargetRevokedPlaceMaximumPlansWhatCoreAccepts(t *testing.T) {
	ctx := context.Background()
	null, unknown := types.StringNull(), types.StringUnknown()
	internal, secret := types.StringValue("internal"), types.StringValue("secret")
	maximum := path.Root("max_data_classification")
	for name, tc := range map[string]struct {
		prior, config types.String
		changes       bool
	}{
		"unset in configuration": {prior: internal, config: null, changes: true},
		"set in configuration":   {prior: null, config: internal, changes: true},
		"not yet known":          {prior: null, config: unknown, changes: true},
		"not yet known, was set": {prior: internal, config: unknown, changes: true},
		"another value":          {prior: internal, config: secret},
	} {
		s := &placesServer{rows: map[string]map[string]any{"build": placeRow("revoked")}}
		r, srv := newPlaces(t, s, "org-1")
		sch := schemaOf(t, r)
		state := placePlan()
		state.ID, state.Status, state.OwnerSpaceKind = types.StringValue("t-1"), types.StringValue("revoked"), types.StringValue("org")
		state.OperatorKind, state.CredentialDelivery = types.StringValue("organization_external"), types.StringValue("one_time_exchange")
		state.IsDefault, state.OrgID = types.BoolValue(false), types.StringValue("org-1")
		state.MaxDataClassification = tc.prior
		before := stateFrom(t, sch, state)
		next := state
		next.MaxDataClassification, next.Status = tc.config, unknown

		proposed := tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, next).Raw}
		planned := resource.ModifyPlanResponse{Plan: proposed}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: before, Plan: proposed}, &planned)
		if planned.Diagnostics.HasError() || planned.Diagnostics.WarningsCount() != 1 {
			t.Fatalf("%s: plan: %v", name, planned.Diagnostics)
		}
		var got types.String
		if diags := planned.Plan.GetAttribute(ctx, maximum, &got); diags.HasError() {
			t.Fatalf("%s: %v", name, diags)
		}
		if !got.Equal(tc.config) && !(got.Equal(tc.prior) && !tc.prior.IsNull() && !tc.config.IsNull()) {
			t.Fatalf("%s: core refuses %s", name, got)
		}
		if planned.Plan.Raw.Equal(before.Raw) == tc.changes {
			t.Fatalf("%s: planned %s", name, planned.Plan.Raw)
		}
		if !tc.changes {
			continue
		}

		if got.IsUnknown() {
			if diags := planned.Plan.SetAttribute(ctx, maximum, secret); diags.HasError() {
				t.Fatalf("%s: %v", name, diags)
			}
		}
		updated := resource.UpdateResponse{State: before}
		r.Update(ctx, resource.UpdateRequest{Plan: planned.Plan, State: before}, &updated)
		if updated.Diagnostics.HasError() || updated.Diagnostics.WarningsCount() != 1 {
			t.Fatalf("%s: update: %v", name, updated.Diagnostics)
		}
		if !updated.State.Raw.Equal(planned.Plan.Raw) {
			t.Fatalf("%s: state %s, planned %s", name, updated.State.Raw, planned.Plan.Raw)
		}

		// A person turns the place on between the plan and the apply.
		s.rows["build"] = placeRow("provisioning")
		reopened := resource.UpdateResponse{State: before}
		r.Update(ctx, resource.UpdateRequest{Plan: planned.Plan, State: before}, &reopened)
		if !reopened.Diagnostics.HasError() {
			t.Fatalf("%s: a place turned on since the plan must be planned again", name)
		}
		if len(srv.called(http.MethodPatch))+len(srv.called(http.MethodPost)) != 0 {
			t.Fatalf("%s: nothing may be sent", name)
		}
	}
}

func TestExecutionTargetReadKeepsWhatIsNotRetired(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		rows          map[string]map[string]any
		org, runner   string
		removed, fail bool
	}{
		"retired":             {rows: map[string]map[string]any{"build": placeRow("revoked")}, org: "org-1"},
		"revoked by a person": {rows: map[string]map[string]any{"build": placeRow("revoked")}, org: "org-1", runner: "active"},
		"not listed":          {rows: map[string]map[string]any{}, org: "org-1", fail: true},
		"another org":         {rows: map[string]map[string]any{}, org: "org-2", fail: true},
	} {
		r, _ := newPlaces(t, &placesServer{rows: tc.rows, runner: tc.runner}, tc.org)
		state := placePlan()
		state.ID, state.Status, state.OwnerSpaceKind = types.StringValue("t-1"), types.StringValue("active"), types.StringValue("org")
		state.OrgID = types.StringValue("org-1")
		before := stateFrom(t, schemaOf(t, r), state)
		resp := resource.ReadResponse{State: before}
		r.Read(ctx, resource.ReadRequest{State: before}, &resp)
		if resp.Diagnostics.HasError() != tc.fail || resp.State.Raw.IsNull() != tc.removed {
			t.Fatalf("%s: removed = %v, diagnostics = %v", name, resp.State.Raw.IsNull(), resp.Diagnostics)
		}
	}
}

func TestExecutionTargetIsDefaultAndClearedSettingsAreSent(t *testing.T) {
	ctx := context.Background()
	s := &placesServer{rows: map[string]map[string]any{}}
	r, srv := newPlaces(t, s, "org-1")
	plan := placePlan()
	plan.IsDefault = types.BoolValue(true)
	plan.MaxDataClassification = types.StringValue("internal")
	plan.Labels = types.MapValueMust(types.StringType, map[string]attr.Value{"pool": types.StringValue("a")})
	created := createPlace(t, r, plan)
	if created.Diagnostics.HasError() || srv.called(http.MethodPost)[0].Body["isDefault"] != true {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	sch := schemaOf(t, r)
	next := placeState(t, created.State)
	next.MaxDataClassification = types.StringNull()
	next.Labels = types.MapValueMust(types.StringType, nil)
	updated := resource.UpdateResponse{State: created.State}
	r.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, next).Raw}, State: created.State}, &updated)
	if updated.Diagnostics.HasError() {
		t.Fatalf("update: %v", updated.Diagnostics)
	}
	body := srv.called(http.MethodPatch)[0].Body
	cleared, sent := body["maxDataClassification"]
	labels, _ := body["labels"].(map[string]any)
	if !sent || cleared != nil || labels == nil || len(labels) != 0 || len(body) != 2 {
		t.Fatalf("body = %v", body)
	}
}

func TestExecutionTargetKeepsAPlaceWhoseDrainFailedAtCreate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			writeData(w, placeRow("provisioning"))
			return
		}
		writeAPIError(w, http.StatusForbidden, "FORBIDDEN", "no")
	}))
	defer srv.Close()
	r := &executionTargetResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	plan := placePlan()
	plan.Draining = types.BoolValue(true)
	resp := createPlace(t, r, plan)
	if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() || placeState(t, resp.State).Draining.ValueBool() {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	for _, want := range []string{"403", "`terraform untaint <address>`", "shuts it for good", machineLoginWrite} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail lacks %q: %s", want, detail)
		}
	}
}

func TestExecutionTargetListIsPagedAndTheOwnPlaceWins(t *testing.T) {
	ctx := context.Background()
	platform, own := placeRow("active"), placeRow("active")
	platform["ownerSpaceKind"], platform["id"] = "system", "t-platform"
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		queries = append(queries, req.URL.RawQuery)
		row, next := platform, "c-2"
		if req.URL.Query().Get("cursor") == "c-2" {
			row, next = own, ""
		}
		writeJSON(w, map[string]any{"data": []any{row}, "pagination": map[string]any{"hasMore": next != "", "nextCursor": next}})
	}))
	defer srv.Close()
	d := &executionTargetDataSource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	var sr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &sr)
	obj := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	values := map[string]tftypes.Value{}
	for name, typ := range obj.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["slug"] = tftypes.NewValue(tftypes.String, "build")
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(obj, values)}}, &resp)
	var got executionTargetModel
	resp.State.Get(ctx, &got)
	if resp.Diagnostics.HasError() || got.ID.ValueString() != "t-1" {
		t.Fatalf("id = %s, diagnostics = %v", got.ID, resp.Diagnostics)
	}
	if len(queries) != 2 || queries[0] != "limit=100" || queries[1] != "cursor=c-2&limit=100" {
		t.Fatalf("queries = %v", queries)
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
	retired := resource.ReadResponse{State: first.State}
	r.Read(ctx, resource.ReadRequest{State: first.State}, &retired)
	if retired.State.Raw.IsNull() || placeState(t, retired.State).Status.ValueString() != "revoked" {
		t.Fatal("a retired place must stay in state")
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

func TestExecutionTargetRefusesAnotherOrg(t *testing.T) {
	ctx := context.Background()
	s := &placesServer{rows: map[string]map[string]any{"build": placeRow("active")}}
	r, srv := newPlaces(t, s, "org-2")
	sch := schemaOf(t, r)
	state := placePlan()
	state.ID, state.Status, state.OwnerSpaceKind = types.StringValue("t-1"), types.StringValue("active"), types.StringValue("org")
	state.OrgID = types.StringValue("org-1")
	plan := state
	plan.Draining = types.BoolValue(true)
	updated := resource.UpdateResponse{State: stateFrom(t, sch, state)}
	r.Update(ctx, resource.UpdateRequest{
		Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw}, State: stateFrom(t, sch, state),
	}, &updated)
	deleted := resource.DeleteResponse{}
	r.Delete(ctx, resource.DeleteRequest{State: stateFrom(t, sch, state)}, &deleted)
	if !updated.Diagnostics.HasError() || !strings.Contains(updated.Diagnostics.Errors()[0].Detail(), "org-1") ||
		!deleted.Diagnostics.HasError() {
		t.Fatalf("update: %v, delete: %v", updated.Diagnostics, deleted.Diagnostics)
	}
	if len(srv.called(http.MethodPatch))+len(srv.called(http.MethodPost)) != 0 {
		t.Fatal("nothing may be changed")
	}
}
