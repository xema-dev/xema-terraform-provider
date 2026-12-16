// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// fakeWireControlPlane answers as the control plane's role
// adapter does (xema-base biomes/control-plane/api/control-plane-api/src/adapters
// role.adapter.ts, unit
// opus-s2-6-controlplane-bindings at 6fdb855b), because no landed control plane
// speaks that shape yet. It follows them where a provider can tell:
//   - role: spec is exactly { slug, displayName, description?, pattern }; `grants`
//     and `assignments` are refused 400 ROLE_SPEC_FIELD_RETIRED; slug and
//     displayName are non-empty strings and pattern an object; a null
//     description reads back absent.
//   - the physical id is the definition id.
type wireControlPlane struct {
	*httptest.Server
	roles map[string]map[string]any
}

func refuse(w http.ResponseWriter, status int, code, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message})
}

func specKeysOutside(spec map[string]any, allowed ...string) []string {
	var extra []string
	for k := range spec {
		ok := false
		for _, a := range allowed {
			ok = ok || a == k
		}
		if !ok {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	return extra
}

func nonEmptyString(v any) bool {
	s, ok := v.(string)
	return ok && s != ""
}

func newWireControlPlane(t *testing.T) *wireControlPlane {
	t.Helper()
	fake := &wireControlPlane{roles: map[string]map[string]any{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Spec map[string]any `json:"spec"`
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		const roleBase = "/control-plane/resources/role"
		switch {
		case r.Method == http.MethodPost && r.URL.Path == roleBase:
			spec := body.Spec
			for _, retired := range []string{"grants", "assignments"} {
				if _, ok := spec[retired]; ok {
					refuse(w, http.StatusBadRequest, "ROLE_SPEC_FIELD_RETIRED", retired+" was removed from the role declaration")
					return
				}
			}
			_, patternIsObject := spec["pattern"].(map[string]any)
			if extra := specKeysOutside(spec, "slug", "displayName", "description", "pattern"); len(extra) > 0 ||
				!nonEmptyString(spec["slug"]) || !nonEmptyString(spec["displayName"]) || !patternIsObject {
				refuse(w, http.StatusUnprocessableEntity, "RESOURCE_SPEC_INVALID", fmt.Sprintf("role spec refused: %v", spec))
				return
			}
			if d, ok := spec["description"]; ok {
				if _, isString := d.(string); !isString {
					refuse(w, http.StatusUnprocessableEntity, "RESOURCE_SPEC_INVALID", "role description must be a string")
					return
				}
			}
			id := "def-" + spec["slug"].(string)
			fake.roles[id] = spec
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "role", "physicalId": id, "managedKey": spec["slug"]})
		case strings.HasPrefix(r.URL.Path, roleBase+"/") && r.Method == http.MethodGet:
			id := strings.TrimPrefix(r.URL.Path, roleBase+"/")
			spec, ok := fake.roles[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			writeData(w, map[string]any{"kind": "role", "physicalId": id, "managedKey": spec["slug"], "spec": spec})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func TestRoleAgainstTheControlPlaneWireShape(t *testing.T) {
	ctx := context.Background()
	fake := newWireControlPlane(t)
	c := client.New(fake.URL, "org-1", "tok", fake.Client())
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)

	// xema_role with a pattern.
	const declared = `{"clauses":[{"actions":"authorization:installation-consent.decide@1","where":{"env":"org"}}]}`
	role := &roleResource{client: c}
	var rsr resource.SchemaResponse
	role.Schema(ctx, resource.SchemaRequest{}, &rsr)
	roleObj := rsr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	rolePlanRaw := tftypes.NewValue(roleObj, map[string]tftypes.Value{
		"id": unknown, "slug": str("consent-deciders"), "display_name": str("Consent deciders"),
		"description": unknown, "pattern": str(declared),
	})
	roleResp := resource.CreateResponse{State: tfsdk.State{Schema: rsr.Schema, Raw: tftypes.NewValue(roleObj, nil)}}
	role.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: rsr.Schema, Raw: rolePlanRaw}}, &roleResp)
	if roleResp.Diagnostics.HasError() {
		t.Fatalf("create role: %v", roleResp.Diagnostics)
	}
	var roleState roleModel
	if diags := roleResp.State.Get(ctx, &roleState); diags.HasError() {
		t.Fatalf("role state: %v", diags)
	}
	if roleState.ID.ValueString() != "def-consent-deciders" {
		t.Fatalf("role id = %v", roleState.ID)
	}
	if eq, _ := roleState.Pattern.StringSemanticEquals(ctx, jsontypes.NewNormalizedValue(declared)); !eq {
		t.Errorf("role pattern read back as %s, declared %s", roleState.Pattern, declared)
	}
	if !roleState.Description.IsNull() {
		t.Errorf("an absent description reads back null, got %v", roleState.Description)
	}
	roleRead := resource.ReadResponse{State: roleResp.State}
	role.Read(ctx, resource.ReadRequest{State: roleResp.State}, &roleRead)
	if roleRead.Diagnostics.HasError() || !roleRead.State.Raw.Equal(roleResp.State.Raw) {
		t.Errorf("the role plan after apply must be empty: read %v", roleRead.Diagnostics)
	}

	// The retired fields are refused by the control plane, so the provider must never send them.
	for _, spec := range []map[string]any{{"slug": "x", "displayName": "X", "pattern": map[string]any{}, "grants": []any{}}} {
		if _, err := c.Create(ctx, roleKind, spec); err == nil {
			t.Error("the fake control plane must refuse grants, as the adapter does")
		}
	}
}
