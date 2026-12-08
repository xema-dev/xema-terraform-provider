// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const consentPath = "/biome-host-api/orgs/org-1/service-consents/sp-ci"

func consentModel(known bool) serviceConsentModel {
	m := serviceConsentModel{
		ID: types.StringUnknown(), Principal: types.StringValue("sp-ci"),
		LenderSubjectID: types.StringUnknown(), DelegationState: types.StringUnknown(), LentAt: types.StringUnknown(),
		RunRootApproval: types.StringValue("pipeline"),
	}
	if known {
		m.ID = types.StringValue("sp-ci")
		m.LenderSubjectID = types.StringValue("user-1")
		m.DelegationState = types.StringValue("held")
		m.LentAt = types.StringValue("2026-11-30T12:00:00.000Z")
		m.RunRootApproval = types.StringValue("pipeline")
	}
	return m
}

func newServiceConsentResource(srv *fakeKindServer) *serviceConsentResource {
	c := client.New("http://control-plane.invalid", "org-1", "tok", srv.Client())
	return &serviceConsentResource{client: c.WithAPIBaseURL(srv.URL)}
}

func lendConsent(t *testing.T, r *serviceConsentResource) resource.CreateResponse {
	t.Helper()
	sch := schemaOf(t, r)
	resp := resource.CreateResponse{State: stateFrom(t, sch, consentModel(false))}
	r.Create(context.Background(), resource.CreateRequest{
		Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, consentModel(false)).Raw},
	}, &resp)
	return resp
}

func TestServiceConsentLendReadRevoke(t *testing.T) {
	ctx := context.Background()
	srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		if c.Path != consentPath {
			http.NotFound(w, nil)
			return
		}
		if c.Method == http.MethodDelete {
			writeData(w, map[string]any{"orgId": "org-1", "principal": "sp-ci", "lenderSubjectId": "user-1", "delegationState": "ended", "lentAt": "2026-11-30T12:00:00.000Z"})
			return
		}
		writeData(w, map[string]any{"orgId": "org-1", "principal": "sp-ci", "lenderSubjectId": "user-1", "delegationState": "held", "lentAt": "2026-11-30T12:00:00.000Z", "runRootApproval": "pipeline"})
	})
	r := newServiceConsentResource(srv)
	created := lendConsent(t, r)
	if created.Diagnostics.HasError() {
		t.Fatalf("lend: %v", created.Diagnostics)
	}
	var got serviceConsentModel
	created.State.Get(ctx, &got)
	if got.ID.ValueString() != "sp-ci" || got.DelegationState.ValueString() != "held" || got.LenderSubjectID.ValueString() != "user-1" {
		t.Fatalf("created = %+v", got)
	}
	if puts := srv.called(http.MethodPut); len(puts) != 1 || puts[0].Path != consentPath {
		t.Fatalf("puts = %+v", puts)
	}

	// No read operation exists: Read keeps state and calls nothing.
	before := len(srv.calls)
	readResp := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &readResp)
	if readResp.Diagnostics.HasError() || readResp.State.Raw.IsNull() || len(srv.calls) != before {
		t.Fatalf("read must keep state without a call: %v", readResp.Diagnostics)
	}

	del := resource.DeleteResponse{State: created.State}
	r.Delete(ctx, resource.DeleteRequest{State: created.State}, &del)
	if del.Diagnostics.HasError() || len(srv.called(http.MethodDelete)) != 1 {
		t.Fatalf("revoke: %v", del.Diagnostics)
	}
}

// The API admits only a person's own user token. A service or delegation
// credential is refused by the API, and the provider shows that refusal as sent.
func TestServiceConsentRefusalIsSurfacedAsSent(t *testing.T) {
	srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"TOKEN_CLASS_NOT_ADMITTED","message":"this route admits only a user token"}`))
	})
	r := newServiceConsentResource(srv)
	resp := lendConsent(t, r)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a refused lend must be an error")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Detail(), "TOKEN_CLASS_NOT_ADMITTED") || !strings.Contains(d.Detail(), "this route admits only a user token") ||
		!strings.Contains(d.Detail(), "403") {
		t.Errorf("detail = %q", d.Detail())
	}
}

func TestServiceConsentRevokeToleratesNotLent(t *testing.T) {
	srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"SERVICE_CONSENT_NOT_LENT","message":"none lent"}`))
	})
	r := newServiceConsentResource(srv)
	sch := schemaOf(t, r)
	st := stateFrom(t, sch, consentModel(true))
	del := resource.DeleteResponse{State: st}
	r.Delete(context.Background(), resource.DeleteRequest{State: st}, &del)
	if del.Diagnostics.HasError() {
		t.Errorf("revoke of a lend that is gone: %v", del.Diagnostics)
	}
}

func TestServiceConsentNeedsTheAPIBaseURL(t *testing.T) {
	srv := newFakeKindServer(t, func(seenCall, http.ResponseWriter) { t.Error("no request may leave") })
	c := client.New("http://control-plane.invalid", "org-1", "tok", srv.Client())
	r := &serviceConsentResource{client: c}
	resp := lendConsent(t, r)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a missing api_base_url must be an error")
	}
	d := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(d, "api_base_url") || !strings.Contains(d, "XEMA_API_BASE_URL") {
		t.Errorf("detail = %q", d)
	}
}

// Only the API's own SERVICE_CONSENT_NOT_LENT 404 is done: any other 404 is an
// error and the resource stays in state.
func TestServiceConsentRevokeOther404IsAnError(t *testing.T) {
	for name, body := range map[string]string{
		"plain body": `Cannot DELETE /biome-host-api/orgs/org-1/service-consents/sp-ci`,
		"other code": `{"code":"ORG_NOT_FOUND","message":"no such org"}`,
		"empty body": ``,
	} {
		t.Run(name, func(t *testing.T) {
			srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(body))
			})
			r := newServiceConsentResource(srv)
			st := stateFrom(t, schemaOf(t, r), consentModel(true))
			del := resource.DeleteResponse{State: st}
			r.Delete(context.Background(), resource.DeleteRequest{State: st}, &del)
			if !del.Diagnostics.HasError() {
				t.Fatal("a 404 that is not SERVICE_CONSENT_NOT_LENT must be an error")
			}
			if del.State.Raw.IsNull() {
				t.Error("the resource must stay in state")
			}
		})
	}
}

func TestServiceConsentRunRootApproval(t *testing.T) {
	ctx := context.Background()
	srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		writeData(w, map[string]any{"orgId": "org-1", "principal": "sp-ci", "lenderSubjectId": "user-1", "delegationState": "held", "lentAt": "2026-11-30T12:00:00.000Z", "runRootApproval": c.Body["runRootApproval"]})
	})
	r := newServiceConsentResource(srv)
	sch := schemaOf(t, r)

	// Absent in configuration: the default `pipeline` is always sent and read back.
	created := lendConsent(t, r)
	if created.Diagnostics.HasError() {
		t.Fatalf("lend: %v", created.Diagnostics)
	}
	if body := srv.called(http.MethodPut)[0].Body; body["runRootApproval"] != "pipeline" {
		t.Errorf("the default must be sent, got %v", body)
	}
	var got serviceConsentModel
	created.State.Get(ctx, &got)
	if got.RunRootApproval.ValueString() != "pipeline" {
		t.Errorf("read back = %v", got.RunRootApproval)
	}

	// Update in place sends the value and reads it back.
	plan := got
	plan.RunRootApproval = types.StringValue("person")
	st := created.State
	up := resource.UpdateResponse{State: st}
	r.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw}, State: st}, &up)
	if up.Diagnostics.HasError() {
		t.Fatalf("update: %v", up.Diagnostics)
	}
	puts := srv.called(http.MethodPut)
	if body := puts[len(puts)-1].Body; body["runRootApproval"] != "person" {
		t.Errorf("body = %v", body)
	}
	var after serviceConsentModel
	up.State.Get(ctx, &after)
	if after.RunRootApproval.ValueString() != "person" {
		t.Errorf("after = %+v", after)
	}
}

func TestServiceConsentRunRootApprovalIsValidatedAndInPlace(t *testing.T) {
	r := &serviceConsentResource{}
	attr, ok := schemaOf(t, r).Attributes["run_root_approval"].(schema.StringAttribute)
	if !ok {
		t.Fatal("run_root_approval must be a string attribute")
	}
	if !attr.Optional || !attr.Computed || attr.Default == nil || len(attr.Validators) != 1 || len(attr.PlanModifiers) != 0 {
		t.Errorf("optional with a default, one validator, no RequiresReplace: %+v", attr)
	}
	v := attr.Validators[0]
	for val, bad := range map[string]bool{"pipeline": false, "person": false, "robot": true} {
		resp := validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(val)}, &resp)
		if resp.Diagnostics.HasError() != bad {
			t.Errorf("%q: error = %v", val, resp.Diagnostics)
		}
	}
}

// An older biome-host drops the field and answers without it: a configured
// value is an error, never recorded as applied.
func TestServiceConsentRunRootApprovalUnacknowledgedIsAnError(t *testing.T) {
	srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
		writeData(w, map[string]any{"orgId": "org-1", "principal": "sp-ci", "lenderSubjectId": "user-1", "delegationState": "held", "lentAt": "2026-11-30T12:00:00.000Z"})
	})
	r := newServiceConsentResource(srv)
	sch := schemaOf(t, r)
	m := consentModel(false)
	m.RunRootApproval = types.StringValue("person")
	plan := tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, m).Raw}

	created := resource.CreateResponse{State: stateFrom(t, sch, consentModel(false))}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &created)
	if !created.Diagnostics.HasError() || !strings.Contains(created.Diagnostics.Errors()[0].Summary(), "run_root_approval") {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	if !created.State.Raw.IsNull() && created.State.Raw.Equal(stateFrom(t, sch, m).Raw) {
		t.Error("person must not be recorded as applied")
	}

	up := resource.UpdateResponse{State: stateFrom(t, sch, consentModel(true))}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: up.State}, &up)
	if !up.Diagnostics.HasError() {
		t.Fatalf("update must refuse an unacknowledged value")
	}
	if d := up.Diagnostics.Errors()[0].Detail(); strings.Contains(d, "no state") || strings.Contains(d, "revoke") {
		t.Errorf("update detail must not send the operator to revoke: %q", d)
	}
	if d := created.Diagnostics.Errors()[0].Detail(); !strings.Contains(d, "revoke") {
		t.Errorf("create detail must say how to recover: %q", d)
	}
	var got serviceConsentModel
	up.State.Get(context.Background(), &got)
	if got.RunRootApproval.ValueString() != "pipeline" {
		t.Errorf("state must keep the prior value, got %v", got.RunRootApproval)
	}
}

// A sent `pipeline` the answer omits is what an older server does anyway: no
// error, and the default is recorded.
func TestServiceConsentPipelineDefaultAgainstAnOlderServer(t *testing.T) {
	srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
		writeData(w, map[string]any{"orgId": "org-1", "principal": "sp-ci", "lenderSubjectId": "user-1", "delegationState": "held", "lentAt": "2026-11-30T12:00:00.000Z"})
	})
	r := newServiceConsentResource(srv)
	sch := schemaOf(t, r)
	prior := consentModel(true)
	prior.RunRootApproval = types.StringNull()
	st := stateFrom(t, sch, prior)
	up := resource.UpdateResponse{State: st}
	r.Update(context.Background(), resource.UpdateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, consentModel(true)).Raw}, State: st}, &up)
	if up.Diagnostics.HasError() {
		t.Fatalf("update: %v", up.Diagnostics)
	}
	var got serviceConsentModel
	up.State.Get(context.Background(), &got)
	if got.RunRootApproval.ValueString() != "pipeline" {
		t.Errorf("state = %v", got.RunRootApproval)
	}
	created := lendConsent(t, r)
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
}
