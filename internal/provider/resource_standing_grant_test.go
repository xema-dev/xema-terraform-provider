// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const (
	grantID    = "cmx3h7u0p000x0ivy8u8ykjsz"
	grantWhere = `{"each":"target","in":["space:org-1"]}`
)

// gatewayGrantServer is the authorization-api behind the gateway: the grant
// routes under /authorization-api/bff/org-admin/grants. live is the grants it
// holds, in list order; revoked ones are not listed (includeRevoked is false).
func gatewayGrantServer(t *testing.T, live map[string]map[string]any) *fakeKindServer {
	t.Helper()
	const base = "/authorization-api/bff/org-admin/grants"
	return newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		switch {
		case c.Method == http.MethodPost && c.Path == base+"/standing":
			grant := map[string]any{"id": grantID, "orgId": "org-1"}
			for k, v := range c.Body {
				if k != "reason" {
					grant[k] = v
				}
			}
			live[grantID] = grant
			w.WriteHeader(http.StatusCreated)
			writeData(w, grant)
		case c.Method == http.MethodGet && strings.HasPrefix(c.Path, base):
			items := []any{}
			for _, g := range live {
				items = append(items, g)
			}
			writeData(w, items)
		case c.Method == http.MethodPost && strings.HasSuffix(c.Path, "/revoke"):
			id := strings.TrimSuffix(strings.TrimPrefix(c.Path, base+"/"), "/revoke")
			if live[id] == nil {
				w.WriteHeader(http.StatusNotFound)
				writeData(w, nil)
				return
			}
			delete(live, id)
			writeData(w, map[string]any{"id": id})
		default:
			http.NotFound(w, nil)
		}
	})
}

func standingGrantPlan(where string) standingGrantModel {
	m := standingGrantModel{
		ID:                  types.StringUnknown(),
		SubjectKind:         types.StringValue("service_principal"),
		SubjectRef:          types.StringValue("sp-1"),
		Capability:          types.StringValue("biome:install@1"),
		Environment:         types.StringValue("production"),
		Reason:              types.StringNull(),
		Where:               jsontypes.NewNormalizedNull(),
		WhereNormalized:     jsontypes.NewNormalizedUnknown(),
		CredentialBindingID: types.StringNull(),
	}
	if where != "" {
		m.Where = jsontypes.NewNormalizedValue(where)
	}
	return m
}

func newStandingGrantResource(srv *fakeKindServer, apiBase string) *standingGrantResource {
	c := client.New("http://control-plane.invalid", "org-1", "tok", srv.Client())
	return &standingGrantResource{client: c.WithAPIBaseURL(apiBase)}
}

func createStandingGrant(t *testing.T, r *standingGrantResource, plan standingGrantModel) resource.CreateResponse {
	t.Helper()
	sch := schemaOf(t, r)
	cfg := plan
	cfg.Reason = types.StringValue("Release engineer installs from develop.")
	resp := resource.CreateResponse{State: stateFrom(t, sch, standingGrantPlan(""))}
	r.Create(context.Background(), resource.CreateRequest{
		Config: tfsdk.Config{Schema: sch, Raw: stateFrom(t, sch, cfg).Raw},
		Plan:   tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw},
	}, &resp)
	return resp
}

func TestStandingGrantSchemaShape(t *testing.T) {
	sch := schemaOf(t, NewStandingGrantResource())
	if !sch.Attributes["reason"].IsWriteOnly() {
		t.Error("`reason` must be write-only: the API never returns it, so state must not hold it")
	}
	for _, name := range []string{"subject_kind", "subject_ref", "capability", "environment", "where", "credential_binding_id"} {
		if _, ok := sch.Attributes[name]; !ok {
			t.Errorf("schema is missing %s", name)
		}
	}
}

func TestStandingGrantCreateReadDelete(t *testing.T) {
	ctx := context.Background()
	live := map[string]map[string]any{}
	srv := gatewayGrantServer(t, live)
	r := newStandingGrantResource(srv, srv.URL+"/")

	created := createStandingGrant(t, r, standingGrantPlan(grantWhere))
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	var got standingGrantModel
	created.State.Get(ctx, &got)
	if got.ID.ValueString() != grantID || !got.Reason.IsNull() || got.Capability.ValueString() != "biome:install@1" {
		t.Fatalf("created = %+v", got)
	}
	posts := srv.called(http.MethodPost)
	if len(posts) != 1 || posts[0].Path != "/authorization-api/bff/org-admin/grants/standing" {
		t.Fatalf("posts = %+v", posts)
	}
	b := posts[0].Body
	if b["reason"] != "Release engineer installs from develop." || b["subjectRef"] != "sp-1" || b["environment"] != "production" {
		t.Errorf("body = %v", b)
	}
	if _, ok := b["orgId"]; ok {
		t.Error("the org is the caller's: orgId must not be sent")
	}
	if _, ok := b["where"].(map[string]any); !ok {
		t.Errorf("where = %v", b["where"])
	}

	readResp := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &readResp)
	if readResp.Diagnostics.HasError() || readResp.State.Raw.IsNull() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}

	delResp := resource.DeleteResponse{State: created.State}
	r.Delete(ctx, resource.DeleteRequest{State: created.State}, &delResp)
	if delResp.Diagnostics.HasError() || len(live) != 0 {
		t.Fatalf("delete: %v, live = %v", delResp.Diagnostics, live)
	}

	// Revoked: the list no longer has it, so a read removes it from state.
	gone := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &gone)
	if gone.Diagnostics.HasError() || !gone.State.Raw.IsNull() {
		t.Fatalf("a revoked grant must leave state: %v", gone.Diagnostics)
	}

	// Revoking a grant that is already gone is done.
	again := resource.DeleteResponse{State: created.State}
	r.Delete(ctx, resource.DeleteRequest{State: created.State}, &again)
	if again.Diagnostics.HasError() {
		t.Errorf("revoking a gone grant: %v", again.Diagnostics)
	}
}

// Importing an existing grant by id reads to the very state a create of the
// same configuration stores, and every attribute that differs replaces: so the
// plan is empty. `reason` is write-only, so it is in neither state nor plan.
func TestStandingGrantImportMatchesCreatedState(t *testing.T) {
	ctx := context.Background()
	for name, where := range map[string]string{"scoped": grantWhere, "unscoped": ""} {
		t.Run(name, func(t *testing.T) {
			live := map[string]map[string]any{}
			srv := gatewayGrantServer(t, live)
			r := newStandingGrantResource(srv, srv.URL)
			created := createStandingGrant(t, r, standingGrantPlan(where))
			if created.Diagnostics.HasError() {
				t.Fatalf("create: %v", created.Diagnostics)
			}
			var want standingGrantModel
			created.State.Get(ctx, &want)

			sch := schemaOf(t, r)
			imp := resource.ImportStateResponse{State: stateFrom(t, sch, standingGrantModel{
				ID: types.StringNull(), SubjectKind: types.StringNull(), SubjectRef: types.StringNull(),
				Capability: types.StringNull(), Environment: types.StringNull(), Reason: types.StringNull(),
				Where: jsontypes.NewNormalizedNull(), WhereNormalized: jsontypes.NewNormalizedNull(),
				CredentialBindingID: types.StringNull(),
			})}
			r.ImportState(ctx, resource.ImportStateRequest{ID: grantID}, &imp)
			if imp.Diagnostics.HasError() {
				t.Fatalf("import: %v", imp.Diagnostics)
			}
			read := resource.ReadResponse{State: imp.State}
			r.Read(ctx, resource.ReadRequest{State: imp.State}, &read)
			if read.Diagnostics.HasError() || read.State.Raw.IsNull() {
				t.Fatalf("read after import: %v", read.Diagnostics)
			}
			var got standingGrantModel
			read.State.Get(ctx, &got)
			if got.ID != want.ID || got.SubjectKind != want.SubjectKind || got.SubjectRef != want.SubjectRef ||
				got.Capability != want.Capability || got.Environment != want.Environment ||
				got.CredentialBindingID != want.CredentialBindingID || !got.Reason.IsNull() ||
				!sameWhere(got.Where, want.Where) || !sameWhere(got.WhereNormalized, want.WhereNormalized) {
				t.Errorf("imported = %+v\n   created = %+v", got, want)
			}
		})
	}
}

func TestStandingGrantRefusalIsSurfacedAsSent(t *testing.T) {
	srv := newFakeKindServer(t, func(_ seenCall, w http.ResponseWriter) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"GRANT_STANDING_GRANTOR_NOT_PERSON","message":"only a person acting directly may write a standing grant"}`))
	})
	r := newStandingGrantResource(srv, srv.URL)
	resp := createStandingGrant(t, r, standingGrantPlan(""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a refused create must be an error")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Detail(), "GRANT_STANDING_GRANTOR_NOT_PERSON") || !strings.Contains(d.Detail(), "only a person acting directly") ||
		!strings.Contains(d.Detail(), "403") {
		t.Errorf("detail = %q", d.Detail())
	}
}

func TestStandingGrantNeedsTheAPIBaseURL(t *testing.T) {
	srv := newFakeKindServer(t, func(seenCall, http.ResponseWriter) { t.Error("no request may leave") })
	r := newStandingGrantResource(srv, "")
	resp := createStandingGrant(t, r, standingGrantPlan(""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a missing api_base_url must be an error")
	}
	d := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(d, "api_base_url") || !strings.Contains(d, "XEMA_API_BASE_URL") {
		t.Errorf("detail = %q", d)
	}
}

// The provider's api_base_url reaches the resources that need it.
func TestProviderAPIBaseURLReachesTheStandingGrant(t *testing.T) {
	live := map[string]map[string]any{grantID: {"id": grantID, "subjectKind": "service_principal", "subjectRef": "sp-1",
		"capability": "biome:install@1", "environment": "production"}}
	srv := gatewayGrantServer(t, live)
	t.Setenv(envAPIBaseURL, srv.URL)
	cfg := configureProvider(t, "http://control-plane.invalid", someOrg)
	if cfg.Diagnostics.HasError() {
		t.Fatalf("configure: %v", cfg.Diagnostics)
	}
	r := &standingGrantResource{}
	var resp resource.ConfigureResponse
	r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: cfg.ResourceData}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("resource configure: %v", resp.Diagnostics)
	}
	g, err := r.client.FindGrant(context.Background(), grantID, client.GrantFilter{})
	if err != nil || g == nil || g.SubjectRef != "sp-1" {
		t.Fatalf("grant = %+v, err = %v", g, err)
	}
}

func deleteStandingGrant(t *testing.T, r *standingGrantResource) resource.DeleteResponse {
	t.Helper()
	sch := schemaOf(t, r)
	st := stateFrom(t, sch, standingGrantModel{
		ID: types.StringValue(grantID), SubjectKind: types.StringValue("service_principal"), SubjectRef: types.StringValue("sp-1"),
		Capability: types.StringValue("biome:install@1"), Environment: types.StringValue("production"), Reason: types.StringNull(),
		Where: jsontypes.NewNormalizedNull(), WhereNormalized: jsontypes.NewNormalizedNull(), CredentialBindingID: types.StringNull(),
	})
	resp := resource.DeleteResponse{State: st}
	r.Delete(context.Background(), resource.DeleteRequest{State: st}, &resp)
	return resp
}

// A 404 from revoke is done only once the list confirms the grant is gone.
func TestStandingGrantRevoke404NeedsTheListToConfirm(t *testing.T) {
	cases := map[string]struct {
		listStatus int
		listed     bool
		wantErr    bool
	}{
		"gone":                  {http.StatusOK, false, false},
		"still listed":          {http.StatusOK, true, true},
		"list also answers 404": {http.StatusNotFound, false, true},
		"list fails":            {http.StatusBadGateway, false, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
				if c.Method == http.MethodPost {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`Cannot POST`))
					return
				}
				if tc.listStatus != http.StatusOK {
					w.WriteHeader(tc.listStatus)
					return
				}
				items := []any{}
				if tc.listed {
					items = append(items, map[string]any{"id": grantID})
				}
				writeData(w, items)
			})
			resp := deleteStandingGrant(t, newStandingGrantResource(srv, srv.URL))
			if resp.Diagnostics.HasError() != tc.wantErr {
				t.Fatalf("error = %v, want %v: %v", resp.Diagnostics.HasError(), tc.wantErr, resp.Diagnostics)
			}
			if tc.wantErr && resp.State.Raw.IsNull() {
				t.Error("a failed destroy must keep the resource in state")
			}
		})
	}
}

// The list is narrowed by the identity fields state holds.
func TestStandingGrantReadNarrowsTheList(t *testing.T) {
	var raw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw = r.URL.RawQuery
		writeData(w, []any{map[string]any{"id": grantID, "subjectKind": "service_principal", "subjectRef": "sp-1",
			"capability": "biome:install@1", "environment": "production"}})
	}))
	t.Cleanup(srv.Close)
	r := &standingGrantResource{client: client.New("http://control-plane.invalid", "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	g, err := r.client.FindGrant(context.Background(), grantID, client.GrantFilter{
		SubjectKind: "service_principal", SubjectRef: "sp-1", Capability: "biome:install@1"})
	if err != nil || g == nil {
		t.Fatalf("grant = %+v, err = %v", g, err)
	}
	for _, want := range []string{"subjectKind=service_principal", "subjectRef=sp-1", "capability=biome%3Ainstall%401", "limit=200"} {
		if !strings.Contains(raw, want) {
			t.Errorf("query %q lacks %q", raw, want)
		}
	}
	if strings.Contains(raw, "environment") {
		t.Errorf("query %q must not filter on the environment", raw)
	}
}

// A grant moved to another environment is still the same grant: state holds
// production, the list answers the id only when no environment is sent, and read
// keeps the resource and takes the new environment.
func TestStandingGrantReadFollowsAnEnvironmentChange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("environment") {
			writeData(w, []any{})
			return
		}
		writeData(w, []any{map[string]any{"id": grantID, "subjectKind": "service_principal", "subjectRef": "sp-1",
			"capability": "biome:install@1", "environment": "staging"}})
	}))
	t.Cleanup(srv.Close)
	r := &standingGrantResource{client: client.New("http://control-plane.invalid", "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	st := stateFrom(t, schemaOf(t, r), standingGrantPlan(grantWhere))
	var m standingGrantModel
	st.Get(context.Background(), &m)
	m.ID = types.StringValue(grantID)
	m.WhereNormalized = m.Where
	st = stateFrom(t, schemaOf(t, r), m)
	resp := resource.ReadResponse{State: st}
	r.Read(context.Background(), resource.ReadRequest{State: st}, &resp)
	if resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var got standingGrantModel
	resp.State.Get(context.Background(), &got)
	if got.Environment.ValueString() != "staging" {
		t.Errorf("environment = %q, want staging", got.Environment.ValueString())
	}
}
