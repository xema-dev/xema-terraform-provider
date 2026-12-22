// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

func TestWarnRefusal(t *testing.T) {
	var none diag.Diagnostics
	warnRefusal(&none, nil)
	if len(none) != 0 {
		t.Fatalf("no refusal adds nothing, got %v", none)
	}

	for _, message := range []string{"no model resolves", "no model resolves."} {
		var diags diag.Diagnostics
		warnRefusal(&diags, &client.Refusal{Code: "AGENT_REFUSED", Message: message})
		if diags.HasError() || diags.WarningsCount() != 1 {
			t.Fatalf("want one warning and no error, got %v", diags)
		}
		const want = "AGENT_REFUSED: no model resolves. It is not in effect until the cause is fixed."
		if diags[0].Summary() != "Saved but refused" || diags[0].Detail() != want {
			t.Errorf("warning = %q / %q", diags[0].Summary(), diags[0].Detail())
		}
	}
}

func TestRefusedAgentWarnsAndIsKeptInState(t *testing.T) {
	ctx := context.Background()
	var spec map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := map[string]any{"kind": "agent", "physicalId": "a-1", "managedKey": "demo"}
		if r.Method == http.MethodGet {
			answer["spec"] = spec
		} else {
			var body struct {
				Spec map[string]any `json:"spec"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			spec = body.Spec
			answer["spec"] = spec
			answer["refusal"] = map[string]any{"code": "AGENT_REFUSED", "message": "no model resolves"}
		}
		writeData(w, answer)
	}))
	defer srv.Close()

	r := &agentResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	obj := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	planned := func(id tftypes.Value, displayName string) tfsdk.Plan {
		return tfsdk.Plan{Schema: sr.Schema, Raw: tftypes.NewValue(obj, map[string]tftypes.Value{
			"id": id, "slug": str("demo"), "version": str("1.0.0"), "display_name": str(displayName),
			"scope": str("Org"), "root": str(`{"kind":"Agent"}`),
			"description": unknown, "capability": unknown, "workspace": unknown,
		})}
	}
	check := func(diags diag.Diagnostics, state tfsdk.State, displayName string) {
		t.Helper()
		if diags.HasError() || diags.WarningsCount() != 1 || diags.Warnings()[0].Summary() != "Saved but refused" {
			t.Fatalf("want one refusal warning and no error, got %v", diags)
		}
		var got agentModel
		if d := state.Get(ctx, &got); d.HasError() {
			t.Fatalf("state: %v", d)
		}
		if got.ID.ValueString() != "a-1" || got.DisplayName.ValueString() != displayName {
			t.Errorf("state = %v / %v", got.ID, got.DisplayName)
		}
	}

	created := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: planned(unknown, "Demo")}, &created)
	check(created.Diagnostics, created.State, "Demo")

	updated := resource.UpdateResponse{State: created.State}
	r.Update(ctx, resource.UpdateRequest{Plan: planned(str("a-1"), "Demo two"), State: created.State}, &updated)
	check(updated.Diagnostics, updated.State, "Demo two")
}
