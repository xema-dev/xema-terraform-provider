// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

type directoryBindingServer struct {
	*httptest.Server
	sent    map[string]any
	deleted bool
}

// fakeDirectoryBindingControlPlane stores the spec it is sent and reads it back
// the way identity-api does: the sources come back sorted by id, and `authority`
// is reported by the server in status, never in spec.
func fakeDirectoryBindingControlPlane(t *testing.T) *directoryBindingServer {
	t.Helper()
	const base = "/control-plane/resources/directory-binding"
	fake := &directoryBindingServer{}
	readSpec := func() map[string]any {
		out := map[string]any{}
		for k, v := range fake.sent {
			out[k] = v
		}
		claim, _ := fake.sent["memberClaim"].(map[string]any)
		sources, _ := claim["sources"].([]any)
		sorted := make([]any, 0, len(sources))
		for _, e := range sources {
			entry := map[string]any{}
			for k, v := range e.(map[string]any) {
				entry[k] = v
			}
			// identity-api keys an app role sent without an id by its value.
			if _, ok := entry["id"]; !ok {
				entry["id"] = entry["value"]
			}
			sorted = append(sorted, entry)
		}
		sort.Slice(sorted, func(i, j int) bool {
			return sorted[i].(map[string]any)["id"].(string) < sorted[j].(map[string]any)["id"].(string)
		})
		out["memberClaim"] = map[string]any{"kind": claim["kind"], "sources": sorted}
		return out
	}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			var body struct {
				Spec map[string]any `json:"spec"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			fake.sent = body.Spec
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == base:
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "directory-binding", "physicalId": "org-1", "managedKey": "default"})
		case r.Method == http.MethodDelete && r.URL.Path == base+"/org-1":
			fake.deleted = true
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == base+"/org-1":
			writeData(w, map[string]any{"kind": "directory-binding", "physicalId": "org-1", "managedKey": "default", "spec": readSpec(), "status": map[string]any{"authority": "claims"}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

// directorySourceIDsInConfigOrder is deliberately not sorted by id: the server reads the sources back sorted.
var directorySourceIDsInConfigOrder = []string{"grp-b", "grp-c", "grp-a"}

func directoryBindingPlan(t *testing.T, sch schema.Schema, id string) (tftypes.Object, tftypes.Value) {
	t.Helper()
	obj := sch.Type().TerraformType(context.Background()).(tftypes.Object)
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	null := tftypes.NewValue(tftypes.String, nil)
	unknown := func(t tftypes.Type) tftypes.Value { return tftypes.NewValue(t, tftypes.UnknownValue) }

	claimType := obj.AttributeTypes["member_claim"].(tftypes.Object)
	sourcesType := claimType.AttributeTypes["sources"].(tftypes.Set)

	idVal := unknown(tftypes.String)
	if id != "" {
		idVal = str(id)
	}
	roleType := sourcesType.ElementType.(tftypes.Object).AttributeTypes["biome_roles"].(tftypes.Set)
	biomeRoles := func(sid string) tftypes.Value {
		if sid != "grp-a" {
			return tftypes.NewValue(roleType, nil)
		}
		role := func(b, r string) tftypes.Value {
			return tftypes.NewValue(roleType.ElementType, map[string]tftypes.Value{"biome": str(b), "role": str(r)})
		}
		return tftypes.NewValue(roleType, []tftypes.Value{role("field-reporting", "sales-rep"), role("crm", "agent")})
	}
	sources := []tftypes.Value{}
	for _, sid := range directorySourceIDsInConfigOrder {
		role := null
		if sid == "grp-a" {
			role = str("org_admin")
		}
		sources = append(sources, tftypes.NewValue(sourcesType.ElementType, map[string]tftypes.Value{
			"id": str(sid), "value": null, "org_role": role,
			"biome_roles": biomeRoles(sid),
		}))
	}
	return obj, tftypes.NewValue(obj, map[string]tftypes.Value{
		"id":                    idVal,
		"provider_ref":          str("entra:tenant-1"),
		"application_client_id": str("app-1"),
		"member_claim": tftypes.NewValue(claimType, map[string]tftypes.Value{
			"kind":    str("GROUP"),
			"sources": tftypes.NewValue(sourcesType, sources),
		}),
		"scim_credential_id": unknown(tftypes.String),
		"authority":          unknown(tftypes.String),
	})
}

func TestDirectoryBindingSpecIsCamelCase(t *testing.T) {
	fake := fakeDirectoryBindingControlPlane(t)
	ctx := context.Background()
	r := &directoryBindingResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	obj, planRaw := directoryBindingPlan(t, sr.Schema, "")

	resp := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: planRaw}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}

	if fake.sent["providerRef"] != "entra:tenant-1" || fake.sent["applicationClientId"] != "app-1" {
		t.Errorf("unexpected scalar spec: %#v", fake.sent)
	}
	claim, _ := fake.sent["memberClaim"].(map[string]any)
	sources, _ := claim["sources"].([]any)
	if claim["kind"] != "GROUP" || len(sources) != 3 {
		t.Fatalf("unexpected memberClaim: %#v", claim)
	}
	if _, ok := claim["values"]; ok {
		t.Errorf("the old values wire must not be sent: %#v", claim)
	}
	if _, ok := fake.sent["roleMap"]; ok {
		t.Errorf("the old roleMap wire must not be sent: %#v", fake.sent)
	}
	byID := map[string]map[string]any{}
	for _, e := range sources {
		src := e.(map[string]any)
		byID[src["id"].(string)] = src
	}
	if byID["grp-a"]["orgRole"] != "org_admin" {
		t.Errorf("grp-a must carry its orgRole: %#v", byID["grp-a"])
	}
	roles, _ := byID["grp-a"]["biomeRoles"].([]any)
	if len(roles) != 2 || roles[0].(map[string]any)["biome"] != "crm" || roles[0].(map[string]any)["role"] != "agent" ||
		roles[1].(map[string]any)["biome"] != "field-reporting" || roles[1].(map[string]any)["role"] != "sales-rep" {
		t.Errorf("grp-a must carry its biomeRoles as sorted {biome, role}: %#v", byID["grp-a"])
	}
	for _, id := range []string{"grp-b", "grp-c"} {
		if _, ok := byID[id]["biomeRoles"]; ok {
			t.Errorf("an unset biome_roles must be omitted (an older identity-api rejects it): %#v", byID[id])
		}
		if _, ok := byID[id]["orgRole"]; ok {
			t.Errorf("an unset org_role must be omitted: %#v", byID[id])
		}
		if _, ok := byID[id]["value"]; ok {
			t.Errorf("an unset value must be omitted: %#v", byID[id])
		}
	}
	if _, ok := fake.sent["scimCredentialId"]; ok {
		t.Errorf("an unset scim_credential_id must be omitted: %#v", fake.sent)
	}

	var got directoryBindingModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "org-1" || got.Authority.ValueString() != "claims" || !got.SCIMCredentialID.IsNull() {
		t.Errorf("unexpected state: %#v", got)
	}
}

// Sources declared out of sorted order read back sorted by the server and must
// leave the state equal to the plan: a set has no order, so there is no diff.
func TestDirectoryBindingUnsortedSourcesReadBackWithoutDiff(t *testing.T) {
	fake := fakeDirectoryBindingControlPlane(t)
	ctx := context.Background()
	r := &directoryBindingResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	obj, planRaw := directoryBindingPlan(t, sr.Schema, "")

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: planRaw}}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}

	readResp := resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}

	var planned, got directoryBindingModel
	if diags := (tfsdk.Plan{Schema: sr.Schema, Raw: planRaw}).Get(ctx, &planned); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	if diags := readResp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if !got.MemberClaim.Equal(planned.MemberClaim) {
		t.Errorf("member_claim drifted after read-back:\nplanned %v\nread    %v", planned.MemberClaim, got.MemberClaim)
	}
}

func TestDirectoryBindingDeleteHitsDelete(t *testing.T) {
	fake := fakeDirectoryBindingControlPlane(t)
	ctx := context.Background()
	r := &directoryBindingResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	obj, planRaw := directoryBindingPlan(t, sr.Schema, "")

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: planRaw}}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}

	delResp := resource.DeleteResponse{State: createResp.State}
	r.Delete(ctx, resource.DeleteRequest{State: createResp.State}, &delResp)
	if delResp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", delResp.Diagnostics)
	}
	if !fake.deleted {
		t.Error("delete did not reach DELETE")
	}
}

func TestDirectoryBindingEnumsAreValidated(t *testing.T) {
	check := func(v validator.String, in string) bool {
		var resp validator.StringResponse
		v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(in)}, &resp)
		return !resp.Diagnostics.HasError()
	}
	kinds := stringOneOfValidator{allowed: directoryMemberClaimKinds}
	roles := stringOneOfValidator{allowed: directoryOrgRoles}
	if !check(kinds, "GROUP") || !check(kinds, "APP_ROLE") || check(kinds, "group") {
		t.Error("member_claim.kind must accept GROUP and APP_ROLE only")
	}
	if !check(roles, "org_owner") || !check(roles, "org_admin") || !check(roles, "org_member") || check(roles, "admin") {
		t.Error("org_role must accept org_owner, org_admin, org_member only")
	}
}

func TestDirectoryBindingSchema(t *testing.T) {
	var resp resource.SchemaResponse
	(&directoryBindingResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	for _, name := range []string{"provider_ref", "application_client_id", "member_claim"} {
		if !resp.Schema.Attributes[name].IsRequired() {
			t.Errorf("%s is required", name)
		}
	}
	claim, ok := resp.Schema.Attributes["member_claim"].(schema.SingleNestedAttribute)
	if !ok {
		t.Fatalf("member_claim must be a single nested attribute")
	}
	if _, ok := claim.Attributes["sources"].(schema.SetNestedAttribute); !ok {
		t.Errorf("member_claim.sources must be a set: the server answers it sorted by id")
	}
	for _, gone := range []string{"values"} {
		if _, ok := claim.Attributes[gone]; ok {
			t.Errorf("member_claim.%s is gone", gone)
		}
	}
	if _, ok := resp.Schema.Attributes["role_map"]; ok {
		t.Errorf("role_map is gone")
	}
	if id := resp.Schema.Attributes["id"]; !id.IsComputed() || id.IsOptional() {
		t.Errorf("id must be Computed and not Optional")
	}
	if a := resp.Schema.Attributes["authority"]; !a.IsComputed() || a.IsOptional() {
		t.Errorf("authority must be Computed and not Optional")
	}
}

func directoryClaimConfig(kind types.String, sources ...map[string]types.String) types.Object {
	elems := make([]attr.Value, 0, len(sources))
	for _, s := range sources {
		value := map[string]attr.Value{"id": types.StringNull(), "value": types.StringNull(), "org_role": types.StringNull(), "biome_roles": flattenBiomeRoles(nil)}
		for k, v := range s {
			value[k] = v
		}
		elems = append(elems, types.ObjectValueMust(directorySourceAttrTypes, value))
	}
	return types.ObjectValueMust(directoryMemberClaimAttrTypes, map[string]attr.Value{
		"kind":    kind,
		"sources": types.SetValueMust(types.ObjectType{AttrTypes: directorySourceAttrTypes}, elems),
	})
}

func TestDirectoryBindingMemberClaimRefusals(t *testing.T) {
	s := types.StringValue
	null := types.StringNull()
	unknown := types.StringUnknown()
	cases := []struct {
		name    string
		claim   types.Object
		refused string
	}{
		{"group with value", directoryClaimConfig(s("GROUP"), map[string]types.String{"id": s("g1"), "value": s("v")}), "g1"},
		{"app role without value", directoryClaimConfig(s("APP_ROLE"), map[string]types.String{"id": s("r1")}), "r1"},
		{"role on some sources", directoryClaimConfig(s("GROUP"),
			map[string]types.String{"id": s("g1"), "org_role": s("org_admin")}, map[string]types.String{"id": s("g2")}), ""},
		{"repeated app role value", directoryClaimConfig(s("APP_ROLE"),
			map[string]types.String{"id": s("r1"), "value": s("same")}, map[string]types.String{"id": s("r2"), "value": s("same")}), "r"},
		{"unknown kind is skipped", directoryClaimConfig(unknown, map[string]types.String{"id": s("g1"), "value": s("v")}), ""},
		{"unknown value is skipped", directoryClaimConfig(s("APP_ROLE"), map[string]types.String{"id": s("r1"), "value": unknown}, map[string]types.String{"id": s("r2")}), ""},
		{"valid group", directoryClaimConfig(s("GROUP"), map[string]types.String{"id": s("g1"), "org_role": s("org_admin")}, map[string]types.String{"id": s("g2"), "org_role": s("org_member")}), ""},
		{"value-only app role", directoryClaimConfig(s("APP_ROLE"), map[string]types.String{"id": null, "value": s("Admin")}), ""},
		{"group without id", directoryClaimConfig(s("GROUP"), map[string]types.String{"id": null}), "object id"},
		{"app role id equal to value", directoryClaimConfig(s("APP_ROLE"), map[string]types.String{"id": s("Admin"), "value": s("Admin")}), "redundant; omit id"},
		{"valid app role", directoryClaimConfig(s("APP_ROLE"), map[string]types.String{"id": s("r1"), "value": s("Admin")}), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var resp validator.ObjectResponse
			memberClaimSourcesValidator{}.ValidateObject(context.Background(),
				validator.ObjectRequest{Path: path.Root("member_claim"), ConfigValue: c.claim}, &resp)
			if c.refused == "" {
				if resp.Diagnostics.HasError() {
					t.Fatalf("must pass: %v", resp.Diagnostics)
				}
				return
			}
			if !resp.Diagnostics.HasError() {
				t.Fatalf("must be refused")
			}
			if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), c.refused) {
				t.Errorf("diagnostic must name source %q: %v", c.refused, resp.Diagnostics)
			}
		})
	}
}

func TestDirectoryBindingEmptyStringsAreRefused(t *testing.T) {
	var resp validator.StringResponse
	stringNonEmptyValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue("")}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Error("an empty value must be refused")
	}
	resp = validator.StringResponse{}
	stringNonEmptyValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue("x")}, &resp)
	if resp.Diagnostics.HasError() {
		t.Error("a non-empty value must pass")
	}
	resp = validator.StringResponse{}
	stringOneOfValidator{allowed: directoryOrgRoles}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue("")}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Error("an empty org_role must be refused")
	}
}

// appRoleRoundTrip creates a one-source APP_ROLE binding, checks the source sent, and reads it back: no diff.
func appRoleRoundTrip(t *testing.T, id tftypes.Value, wantID any) {
	t.Helper()
	fake := fakeDirectoryBindingControlPlane(t)
	ctx := context.Background()
	r := &directoryBindingResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	obj, planRaw := directoryBindingPlan(t, sr.Schema, "")

	claimType := obj.AttributeTypes["member_claim"].(tftypes.Object)
	sourcesType := claimType.AttributeTypes["sources"].(tftypes.Set)
	source := tftypes.NewValue(sourcesType.ElementType, map[string]tftypes.Value{
		"id": id, "value": str("Admin"), "org_role": tftypes.NewValue(tftypes.String, nil),
		"biome_roles": tftypes.NewValue(sourcesType.ElementType.(tftypes.Object).AttributeTypes["biome_roles"], nil),
	})
	var planVals map[string]tftypes.Value
	if err := planRaw.As(&planVals); err != nil {
		t.Fatal(err)
	}
	planVals["member_claim"] = tftypes.NewValue(claimType, map[string]tftypes.Value{
		"kind":    str("APP_ROLE"),
		"sources": tftypes.NewValue(sourcesType, []tftypes.Value{source}),
	})
	planRaw = tftypes.NewValue(obj, planVals)

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: planRaw}}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	claim, _ := fake.sent["memberClaim"].(map[string]any)
	sent, _ := claim["sources"].([]any)
	if len(sent) != 1 || sent[0].(map[string]any)["value"] != "Admin" {
		t.Fatalf("the APP_ROLE value must be sent: %#v", claim)
	}
	gotID, hasID := sent[0].(map[string]any)["id"]
	if wantID == nil && hasID {
		t.Fatalf("an unset id must be omitted from the request, got %#v", gotID)
	}
	if wantID != nil && gotID != wantID {
		t.Fatalf("the id must be sent as set: %#v", sent[0])
	}

	readResp := resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	var planned, got directoryBindingModel
	if diags := (tfsdk.Plan{Schema: sr.Schema, Raw: planRaw}).Get(ctx, &planned); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	if diags := readResp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if !got.MemberClaim.Equal(planned.MemberClaim) {
		t.Errorf("member_claim drifted after read-back:\nplanned %v\nread    %v", planned.MemberClaim, got.MemberClaim)
	}
}

// An APP_ROLE source with an id and a value sends both and reads them back unchanged.
func TestDirectoryBindingAppRoleRoundTrip(t *testing.T) {
	appRoleRoundTrip(t, tftypes.NewValue(tftypes.String, "role-1"), "role-1")
}

// A value-only APP_ROLE source omits the id from the request and reads back
// (the server answers its value as the id) without drift.
func TestDirectoryBindingValueOnlyAppRoleRoundTrip(t *testing.T) {
	appRoleRoundTrip(t, tftypes.NewValue(tftypes.String, nil), nil)
}

func TestFlattenBiomeRoles(t *testing.T) {
	if got := flattenBiomeRoles(nil); !got.IsNull() {
		t.Errorf("absent must read back null: %v", got)
	}
	if got := flattenBiomeRoles([]any{}); !got.IsNull() {
		t.Errorf("empty must read back null: %v", got)
	}
	got := flattenBiomeRoles([]any{map[string]any{"biome": "crm", "role": "agent"}})
	if len(got.Elements()) != 1 {
		t.Fatalf("one role expected: %v", got)
	}
	if out := expandBiomeRoles(got); len(out) != 1 || out[0].(map[string]any)["role"] != "agent" {
		t.Errorf("expand must invert flatten: %#v", out)
	}
	if out := expandBiomeRoles(flattenBiomeRoles(nil)); out != nil {
		t.Errorf("null expands to nothing: %#v", out)
	}
}

func TestDirectoryBindingBiomeRoleRefPartsAreValidated(t *testing.T) {
	for in, bad := range map[string]bool{"crm": false, "": true, "a:b": true, ":": true} {
		var resp validator.StringResponse
		stringRefPartValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(in)}, &resp)
		if resp.Diagnostics.HasError() != bad {
			t.Errorf("%q: refused=%v want %v", in, resp.Diagnostics.HasError(), bad)
		}
	}
	var resp validator.SetResponse
	setMinOneValidator{}.ValidateSet(context.Background(), validator.SetRequest{
		ConfigValue: types.SetValueMust(types.ObjectType{AttrTypes: directoryBiomeRoleAttrTypes}, nil),
	}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Error("an empty biome_roles set must be refused (it would read back null)")
	}
}

// Removing biome_roles from a source sends no biomeRoles and reads back null.
func TestDirectoryBindingUpdateRemovesBiomeRoles(t *testing.T) {
	fake := fakeDirectoryBindingControlPlane(t)
	ctx := context.Background()
	r := &directoryBindingResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	obj, planRaw := directoryBindingPlan(t, sr.Schema, "")

	createResp := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: planRaw}}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}

	_, updateRaw := directoryBindingPlan(t, sr.Schema, "org-1")
	var next directoryBindingModel
	plan := tfsdk.Plan{Schema: sr.Schema, Raw: updateRaw}
	if diags := plan.Get(ctx, &next); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	claim := next.MemberClaim.Attributes()
	set, _ := claim["sources"].(types.Set)
	sources := []attr.Value{}
	for _, e := range set.Elements() {
		obj, _ := e.(types.Object)
		a := obj.Attributes()
		a["biome_roles"] = flattenBiomeRoles(nil)
		sources = append(sources, types.ObjectValueMust(directorySourceAttrTypes, a))
	}
	next.MemberClaim = types.ObjectValueMust(directoryMemberClaimAttrTypes, map[string]attr.Value{
		"kind":    claim["kind"],
		"sources": types.SetValueMust(types.ObjectType{AttrTypes: directorySourceAttrTypes}, sources),
	})
	if diags := plan.Set(ctx, &next); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}

	updateResp := resource.UpdateResponse{State: createResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: createResp.State}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updateResp.Diagnostics)
	}
	sentClaim, _ := fake.sent["memberClaim"].(map[string]any)
	sent, _ := sentClaim["sources"].([]any)
	if len(sent) != len(directorySourceIDsInConfigOrder) {
		t.Fatalf("every source must be sent: %#v", sentClaim)
	}
	for _, e := range sent {
		if _, ok := e.(map[string]any)["biomeRoles"]; ok {
			t.Errorf("removed biome_roles must not be sent: %#v", e)
		}
	}
	var got directoryBindingModel
	if diags := updateResp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if !got.MemberClaim.Equal(next.MemberClaim) {
		t.Errorf("member_claim drifted after update:\nplanned %v\nread    %v", next.MemberClaim, got.MemberClaim)
	}
}

// State written before biome_roles existed decodes with it null and refreshes
// without a diff.
func TestDirectoryBindingReadsStateWithoutBiomeRoles(t *testing.T) {
	fake := fakeDirectoryBindingControlPlane(t)
	fake.sent = map[string]any{
		"providerRef":         "entra:tenant-1",
		"applicationClientId": "app-1",
		"memberClaim": map[string]any{"kind": "GROUP", "sources": []any{
			map[string]any{"id": "g1", "orgRole": "org_admin"},
		}},
	}
	ctx := context.Background()
	r := &directoryBindingResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)

	old := tfprotov6.RawState{JSON: []byte(`{"id":"org-1","provider_ref":"entra:tenant-1","application_client_id":"app-1",` +
		`"member_claim":{"kind":"GROUP","sources":[{"id":"g1","value":null,"org_role":"org_admin"}]},` +
		`"scim_credential_id":null,"authority":"claims"}`)}
	raw, err := old.Unmarshal(sr.Schema.Type().TerraformType(ctx))
	if err != nil {
		t.Fatalf("old state must decode: %v", err)
	}
	state := tfsdk.State{Schema: sr.Schema, Raw: raw}
	readResp := resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	if !readResp.State.Raw.Equal(raw) {
		t.Errorf("refresh changed old state:\nbefore %v\nafter  %v", raw, readResp.State.Raw)
	}
}
