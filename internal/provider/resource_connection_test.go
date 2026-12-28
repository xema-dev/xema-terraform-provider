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

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// connectionAnswering is a connection resource whose control plane answers every
// request with status, and the state of one held connection of the given tier.
func connectionAnswering(t *testing.T, status int, tier types.String) (*connectionResource, tfsdk.State) {
	t.Helper()
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "NOT_FOUND", "message": "no such connection"})
	}))
	t.Cleanup(srv.Close)

	r := &connectionResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	state := tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)}
	if diags := state.Set(ctx, &connectionModel{ID: types.StringValue("conn-1"), ScopeTier: tier}); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	return r, state
}

func TestConnectionReadNotFound(t *testing.T) {
	for name, tc := range map[string]struct {
		tier types.String
		kept bool
	}{
		"org":          {types.StringValue("org"), false},
		"project":      {types.StringValue("project"), true},
		"user":         {types.StringValue("user"), true},
		"tier unknown": {types.StringNull(), false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r, state := connectionAnswering(t, http.StatusNotFound, tc.tier)
			resp := resource.ReadResponse{State: state}
			r.Read(ctx, resource.ReadRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("read failed: %v", resp.Diagnostics)
			}
			if kept := !resp.State.Raw.IsNull(); kept != tc.kept {
				t.Fatalf("kept in state = %v, want %v", kept, tc.kept)
			}
			if warned := resp.Diagnostics.WarningsCount() == 1; warned != tc.kept {
				t.Fatalf("warned = %v, want %v: %v", warned, tc.kept, resp.Diagnostics)
			}
		})
	}
}

func TestConnectionDeleteNotFound(t *testing.T) {
	for name, tc := range map[string]struct {
		tier    types.String
		refused bool
		says    string
	}{
		"org":     {types.StringValue("org"), false, ""},
		"project": {types.StringValue("project"), true, "An administrator who may delete it can do so (DELETE /org-connections/conn-1"},
		"user":    {types.StringValue("user"), true, "Its owner can delete it with their own login"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r, state := connectionAnswering(t, http.StatusNotFound, tc.tier)
			resp := resource.DeleteResponse{State: state}
			r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() != tc.refused {
				t.Fatalf("refused = %v, want %v: %v", resp.Diagnostics.HasError(), tc.refused, resp.Diagnostics)
			}
			if tc.refused && !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "may still exist") {
				t.Fatalf("the refusal claims more than a 404 proves: %v", resp.Diagnostics)
			}
			if tc.refused && !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), tc.says) {
				t.Fatalf("the refusal does not name who may delete it: %v", resp.Diagnostics)
			}
		})
	}
}

func TestConnectionDeleteRefusedStaysAnError(t *testing.T) {
	ctx := context.Background()
	r, state := connectionAnswering(t, http.StatusForbidden, types.StringValue("org"))
	resp := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a refused delete was reported as done")
	}
}

func TestConnectionModifyPlan(t *testing.T) {
	ctx := context.Background()
	var sr resource.SchemaResponse
	(&connectionResource{}).Schema(ctx, resource.SchemaRequest{}, &sr)
	null := tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)
	planned := func(tier, name types.String) tftypes.Value {
		state := tfsdk.State{Schema: sr.Schema, Raw: null}
		m := &connectionModel{ID: types.StringValue("conn-1"), ScopeTier: tier, Name: name}
		if diags := state.Set(ctx, m); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		return state.Raw
	}
	held := func(tier, name string) tftypes.Value {
		return planned(types.StringValue(tier), types.StringValue(name))
	}
	for name, tc := range map[string]struct {
		state, plan tftypes.Value
		refused     bool
	}{
		"new org":            {null, held("org", "a"), false},
		"new user":           {null, held("user", "a"), true},
		"new project":        {null, held("project", "a"), true},
		"imported unchanged": {held("project", "a"), held("project", "a"), false},
		"imported renamed":   {held("project", "a"), held("project", "b"), true},
		"imported retiered":  {held("user", "a"), held("org", "a"), true},
		"org renamed":        {held("org", "a"), held("org", "b"), false},
		"imported destroyed": {held("user", "a"), null, false},
		// Unknown until apply: a new tier is judged then; an imported name may replace.
		"new, tier unknown":              {null, planned(types.StringUnknown(), types.StringValue("a")), false},
		"imported, name unknown":         {held("project", "a"), planned(types.StringValue("project"), types.StringUnknown()), true},
		"imported, tier unknown":         {held("user", "a"), planned(types.StringUnknown(), types.StringValue("a")), true},
		"org renamed to an unknown name": {held("org", "a"), planned(types.StringValue("org"), types.StringUnknown()), false},
	} {
		t.Run(name, func(t *testing.T) {
			req := resource.ModifyPlanRequest{
				State: tfsdk.State{Schema: sr.Schema, Raw: tc.state},
				Plan:  tfsdk.Plan{Schema: sr.Schema, Raw: tc.plan},
			}
			resp := resource.ModifyPlanResponse{Plan: req.Plan}
			(&connectionResource{}).ModifyPlan(ctx, req, &resp)
			if resp.Diagnostics.HasError() != tc.refused {
				t.Fatalf("refused = %v, want %v: %v", resp.Diagnostics.HasError(), tc.refused, resp.Diagnostics)
			}
		})
	}
}

func TestConnectionCreateKeepsTheIDWhenTheReadFails(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == http.MethodPost {
			writeData(w, map[string]any{"physicalId": "conn-9"})
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "FORBIDDEN", "message": "no"})
	}))
	t.Cleanup(srv.Close)
	r := &connectionResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	null := tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)
	planned := tfsdk.State{Schema: sr.Schema, Raw: null}
	if diags := planned.Set(ctx, &connectionModel{ID: types.StringUnknown(), ScopeTier: types.StringValue("org"), EndpointRevision: types.Int64Unknown()}); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: null}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: planned.Raw}}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("the failed read was not reported")
	}
	var got connectionModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "conn-9" || !got.EndpointRevision.IsNull() {
		t.Fatalf("state = %v / %v", got.ID, got.EndpointRevision)
	}
}
