// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const oneTimeCode = "ONE-TIME-CODE"

// runnersServer is the runner routes of one place, of either scope. drainTo is
// the state a drain leaves the runner in. drainStatus, when set, is what a drain
// is refused with; drainForgets empties the list once a drain is accepted.
type runnersServer struct {
	rows         []map[string]any
	drainTo      string
	drainStatus  int
	drainForgets bool
}

func (s *runnersServer) start(t *testing.T) *fakeKindServer {
	t.Helper()
	return newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		switch {
		case c.Method == http.MethodGet:
			items := []any{}
			for _, row := range s.rows {
				items = append(items, row)
			}
			writeJSON(w, map[string]any{"data": items, "pagination": map[string]any{"hasMore": false}})
		case c.Method == http.MethodPost && strings.HasSuffix(c.Path, "/drain"):
			if s.drainStatus != 0 {
				writeAPIError(w, s.drainStatus, "NOT_FOUND", "no such runner")
				return
			}
			s.rows[0]["desiredState"] = "revoked"
			s.rows[0]["observedState"] = s.drainTo
			writeData(w, s.rows[0])
			if s.drainForgets {
				s.rows = nil
			}
		case c.Method == http.MethodPost:
			row := map[string]any{"id": "en-1", "executionTargetId": "t-1", "observedState": "pending_claim"}
			for k, v := range c.Body {
				row[k] = v
			}
			s.rows = append(s.rows, row)
			answer := map[string]any{"claimCode": oneTimeCode, "challengeRef": oneTimeCode}
			for k, v := range row {
				answer[k] = v
			}
			writeData(w, answer)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func newRunners(t *testing.T, s *runnersServer, org string) (*runnerEnrollmentResource, *fakeKindServer) {
	t.Helper()
	srv := s.start(t)
	return &runnerEnrollmentResource{
		client: client.New(srv.URL, org, "tok", srv.Client()).WithAPIBaseURL(srv.URL),
		wait:   20 * time.Millisecond, poll: time.Millisecond,
	}, srv
}

func runnerPlan() runnerEnrollmentModel {
	set := func(v string) types.Set { return types.SetValueMust(types.StringType, strList(v).Elements()) }
	return runnerEnrollmentModel{
		ID: types.StringUnknown(), ExecutionTargetID: types.StringValue("t-1"), Name: types.StringValue("box"),
		AllowedEnvironmentIDs: set("development"), MaxTrustTier: types.StringValue("verified"),
		AllowedLocalities: set("cloud"), AllowedKinds: set("cloud"), WorkKinds: set("jobs"),
		InFlightPolicy: types.StringValue("cancel"),
		ObservedState:  types.StringUnknown(), ClaimExpired: types.BoolUnknown(),
	}
}

func createRunner(t *testing.T, r *runnerEnrollmentResource) resource.CreateResponse {
	t.Helper()
	ctx := context.Background()
	sch := schemaOf(t, r)
	obj := sch.Type().TerraformType(ctx).(tftypes.Object)
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, runnerPlan()).Raw}}, &resp)
	return resp
}

func TestRunnerEnrollmentKeepsNoCodeAndFollowsTheScope(t *testing.T) {
	for org, route := range map[string]string{
		"org-1": "/biome-host-api/runtimes/t-1/enrollments",
		"":      "/biome-host-api/platform/runtimes/t-1/enrollments",
	} {
		r, srv := newRunners(t, &runnersServer{}, org)
		resp := createRunner(t, r)
		if resp.Diagnostics.HasError() {
			t.Fatalf("create: %v", resp.Diagnostics)
		}
		if got := srv.called(http.MethodPost)[0].Path; got != route {
			t.Fatalf("route = %s, want %s", got, route)
		}
		if strings.Contains(resp.State.Raw.String(), oneTimeCode) ||
			strings.Contains(fmt.Sprint(resp.Diagnostics), oneTimeCode) {
			t.Fatal("the one-time code must not reach state or diagnostics")
		}
		if resp.Diagnostics.WarningsCount() != 1 {
			t.Fatalf("the create must say a person fetches the code: %v", resp.Diagnostics)
		}
	}
}

func TestRunnerEnrollmentReadKeepsWhatTheListLeavesOut(t *testing.T) {
	ctx := context.Background()
	s := &runnersServer{rows: []map[string]any{{
		"id": "en-1", "executionTargetId": "t-1", "hostName": "box", "desiredState": "active",
		"observedState": "active", "inFlightPolicy": "cancel",
	}}}
	r, _ := newRunners(t, s, "org-1")
	sch := schemaOf(t, r)
	prior := runnerPlan()
	prior.ID, prior.ObservedState, prior.ClaimExpired = types.StringValue("en-1"), types.StringValue("active"), types.BoolValue(false)
	before := stateFrom(t, sch, prior)
	resp := resource.ReadResponse{State: before}
	r.Read(ctx, resource.ReadRequest{State: before}, &resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.Equal(before.Raw) {
		t.Fatalf("read changed the state: %v %v", resp.Diagnostics, resp.State.Raw)
	}

	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "t-1/en-1"}, &imported)
	read := resource.ReadResponse{State: imported.State}
	r.Read(ctx, resource.ReadRequest{State: imported.State}, &read)
	var got runnerEnrollmentModel
	read.State.Get(ctx, &got)
	if got.Name.ValueString() != "box" || !got.AllowedEnvironmentIDs.IsNull() || !got.MaxTrustTier.IsNull() ||
		len(got.WorkKinds.Elements()) != 1 {
		t.Fatalf("imported = %+v", got)
	}

	s.rows[0]["observedState"] = "revoked"
	gone := resource.ReadResponse{State: before}
	r.Read(ctx, resource.ReadRequest{State: before}, &gone)
	if !gone.State.Raw.IsNull() {
		t.Fatal("a revoked runner must leave the state")
	}
}

func TestRunnerEnrollmentDeleteWaitsForTheRevocation(t *testing.T) {
	ctx := context.Background()
	for _, drainTo := range []string{"revoked", "draining"} {
		s := &runnersServer{drainTo: drainTo, rows: []map[string]any{{"id": "en-1", "observedState": "active"}}}
		r, srv := newRunners(t, s, "org-1")
		state := runnerPlan()
		state.ID = types.StringValue("en-1")
		state.ObservedState, state.ClaimExpired = types.StringValue("active"), types.BoolValue(false)
		resp := resource.DeleteResponse{}
		r.Delete(ctx, resource.DeleteRequest{State: stateFrom(t, schemaOf(t, r), state)}, &resp)
		if len(srv.called(http.MethodPost)) != 1 {
			t.Fatal("destroy drains once")
		}
		if drainTo == "revoked" {
			if resp.Diagnostics.HasError() {
				t.Fatalf("delete: %v", resp.Diagnostics)
			}
			continue
		}
		if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "confirm the machine is gone") {
			t.Fatalf("diagnostics = %v", resp.Diagnostics)
		}
	}
}

func enrolledRunnerState(t *testing.T, r *runnerEnrollmentResource) tfsdk.State {
	t.Helper()
	m := runnerPlan()
	m.ID = types.StringValue("en-1")
	m.ObservedState, m.ClaimExpired = types.StringValue("active"), types.BoolValue(false)
	return stateFrom(t, schemaOf(t, r), m)
}

func requireAbsentRunner(t *testing.T, diags diag.Diagnostics, scope string) {
	t.Helper()
	if !diags.HasError() {
		t.Fatal("an unlisted runner must be an error")
	}
	detail := diags.Errors()[0].Detail()
	for _, want := range []string{"en-1", "t-1", scope, "Nothing was changed in state", "terraform state rm <address>"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail lacks %q: %s", want, detail)
		}
	}
}

func TestRunnerEnrollmentAbsentFromTheListKeepsTheState(t *testing.T) {
	ctx := context.Background()
	for org, scope := range map[string]string{"org-1": "the organization org-1", "": "the platform"} {
		r, _ := newRunners(t, &runnersServer{}, org)
		before := enrolledRunnerState(t, r)
		read := resource.ReadResponse{State: before}
		r.Read(ctx, resource.ReadRequest{State: before}, &read)
		requireAbsentRunner(t, read.Diagnostics, scope)
		if !read.State.Raw.Equal(before.Raw) {
			t.Fatal("read must keep the state")
		}

		r, _ = newRunners(t, &runnersServer{drainStatus: http.StatusNotFound}, org)
		refused := resource.DeleteResponse{State: before}
		r.Delete(ctx, resource.DeleteRequest{State: before}, &refused)
		requireAbsentRunner(t, refused.Diagnostics, scope)

		s := &runnersServer{drainTo: "draining", drainForgets: true,
			rows: []map[string]any{{"id": "en-1", "observedState": "active"}}}
		r, _ = newRunners(t, s, org)
		drained := resource.DeleteResponse{State: before}
		r.Delete(ctx, resource.DeleteRequest{State: before}, &drained)
		requireAbsentRunner(t, drained.Diagnostics, scope)
		if !strings.Contains(drained.Diagnostics.Errors()[0].Detail(), "its end cannot be confirmed") {
			t.Fatalf("diagnostics = %v", drained.Diagnostics)
		}
	}
}

func TestRunnerEnrollmentDeleteOnARefusedDrainFollowsTheList(t *testing.T) {
	ctx := context.Background()
	for observed, gone := range map[string]bool{"revoked": true, "active": false} {
		s := &runnersServer{drainStatus: http.StatusNotFound,
			rows: []map[string]any{{"id": "en-1", "observedState": observed}}}
		r, _ := newRunners(t, s, "org-1")
		resp := resource.DeleteResponse{}
		r.Delete(ctx, resource.DeleteRequest{State: enrolledRunnerState(t, r)}, &resp)
		if resp.Diagnostics.HasError() == gone {
			t.Fatalf("%s: diagnostics = %v", observed, resp.Diagnostics)
		}
	}
}

func TestRunnerEnrollmentRefusesBadListValuesAtPlan(t *testing.T) {
	ctx := context.Background()
	attributes := schemaOf(t, NewRunnerEnrollmentResource()).Attributes
	for name, tc := range map[string]struct{ good, bad string }{
		"allowed_environment_ids": {good: "development", bad: "environment:development"},
		"allowed_localities":      {good: "cloud", bad: "clod"},
		"allowed_kinds":           {good: "mcp-external", bad: "locl"},
		"work_kinds":              {good: "processes", bad: "job"},
	} {
		attribute, ok := attributes[name].(schema.SetAttribute)
		if !ok {
			t.Fatalf("%s is not a set", name)
		}
		for value, wantError := range map[string]bool{tc.good: false, tc.bad: true} {
			set := types.SetValueMust(types.StringType, strList(value).Elements())
			resp := validator.SetResponse{}
			for _, v := range attribute.Validators {
				v.ValidateSet(ctx, validator.SetRequest{ConfigValue: set}, &resp)
			}
			if resp.Diagnostics.HasError() != wantError {
				t.Errorf("%s = %q: %v", name, value, resp.Diagnostics)
			}
		}
	}
}

func TestRunnerEnrollmentCreateThatFailsWritesNoState(t *testing.T) {
	for name, tc := range map[string]struct {
		status       int
		body, expect string
	}{
		"missing route": {status: http.StatusNotFound, body: "", expect: "404"},
		"name in use": {
			status: http.StatusConflict, body: `{"code":"RUNNER_ENROLLMENT_NAME_IN_USE","message":"taken"}`,
			expect: "answer was lost",
		},
		"malformed answer": {
			status: http.StatusOK, body: `{"data":{"claimCode":"` + oneTimeCode + `","claimExpired":"` + oneTimeCode + `"}}`,
			expect: "decode",
		},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		var logged bytes.Buffer
		log.SetOutput(&logged)
		r := &runnerEnrollmentResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
		resp := createRunner(t, r)
		log.SetOutput(os.Stderr)
		srv.Close()
		said := fmt.Sprint(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() || !strings.Contains(said, tc.expect) {
			t.Errorf("%s: %s", name, said)
		}
		if strings.Contains(said+logged.String(), oneTimeCode) {
			t.Errorf("%s leaked the one-time code", name)
		}
	}
}

func TestRunnerEnrollmentAfterImportRecordsWithAWarningAndThenPlansNothing(t *testing.T) {
	ctx := context.Background()
	s := &runnersServer{rows: []map[string]any{{
		"id": "en-1", "executionTargetId": "t-1", "hostName": "box", "observedState": "active",
		"inFlightPolicy": "cancel", "claimExpired": true,
	}}}
	r, srv := newRunners(t, s, "org-1")
	sch := schemaOf(t, r)
	imported := runnerPlan()
	imported.ID, imported.ObservedState, imported.ClaimExpired = types.StringValue("en-1"), types.StringValue("active"), types.BoolValue(false)
	imported.AllowedEnvironmentIDs, imported.AllowedLocalities = types.SetNull(types.StringType), types.SetNull(types.StringType)
	imported.AllowedKinds, imported.MaxTrustTier = types.SetNull(types.StringType), types.StringNull()
	declared := runnerPlan()
	declared.ID = types.StringValue("en-1")
	updated := resource.UpdateResponse{State: stateFrom(t, sch, imported)}
	r.Update(ctx, resource.UpdateRequest{
		Plan:  tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, declared).Raw},
		State: stateFrom(t, sch, imported),
	}, &updated)
	if updated.Diagnostics.HasError() || updated.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("update: %v", updated.Diagnostics)
	}
	read := resource.ReadResponse{State: updated.State}
	r.Read(ctx, resource.ReadRequest{State: updated.State}, &read)
	// An expired code is only reported: nothing the configuration states differs.
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(updated.State.Raw) {
		t.Fatalf("read after the update changed the state: %v", read.Diagnostics)
	}
	if len(srv.called(http.MethodPost)) != 0 {
		t.Fatal("recording must change nothing")
	}
}

func TestPlaceErrorSaysWhatARefusalMeans(t *testing.T) {
	for name, tc := range map[string]struct {
		status         int
		code           string
		platform       bool
		want, mustMiss string
	}{
		"403":               {status: http.StatusForbidden, want: machineLoginPlaceActs},
		"403 shut":          {status: http.StatusForbidden, code: codeShutPersonOnly, want: "a person does it", mustMiss: machineLoginPlaceActs},
		"403 default place": {status: http.StatusForbidden, code: codeOrgDefaultPlace, want: "default place", mustMiss: machineLoginPlaceActs},
		"403 platform":      {status: http.StatusForbidden, platform: true, want: "set the provider `org`", mustMiss: machineLoginPlaceActs},
		"404":               {status: http.StatusNotFound, want: "too old to have this route"},
		"404 platform":      {status: http.StatusNotFound, platform: true, want: "too old to have this route", mustMiss: "a member's own"},
		"409":               {status: http.StatusConflict, mustMiss: "\n"},
	} {
		var diags diag.Diagnostics
		addPlaceError(&diags, tc.platform, &client.APIError{Status: tc.status, Code: tc.code}, "Failed")
		detail := diags.Errors()[0].Detail()
		if !strings.Contains(detail, tc.want) || (tc.mustMiss != "" && strings.Contains(detail, tc.mustMiss)) {
			t.Errorf("%s: %s", name, detail)
		}
	}
}

func TestPlaceActErrorSaysOnlyWhatThatActNeeds(t *testing.T) {
	for name, note := range map[string]string{"retire": machineLoginRetire, "write": machineLoginWrite} {
		var diags diag.Diagnostics
		addPlaceActError(&diags, &client.APIError{Status: http.StatusForbidden}, "Failed", note)
		detail := diags.Errors()[0].Detail()
		if !strings.Contains(detail, note) || strings.Contains(detail, "terraform destroy") != (name == "retire") {
			t.Errorf("%s: %s", name, detail)
		}
	}
}

func TestRunnerEnrollmentRefusalFollowsTheScope(t *testing.T) {
	for org, want := range map[string]string{"org-1": machineLoginPlaceActs, "": "set the provider `org`"} {
		srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
			writeAPIError(w, http.StatusForbidden, "FORBIDDEN", "no")
		})
		r := &runnerEnrollmentResource{client: client.New(srv.URL, org, "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
		resp := createRunner(t, r)
		if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), want) {
			t.Errorf("org %q: %v", org, resp.Diagnostics)
		}
	}
}
