// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const imagesRoute = "/workspace-orchestrator-api/org-runtime-images"

// imagesServer holds one worker image: its revisions, releases and the keys it
// was registered with.
type imagesServer struct {
	revisions []map[string]any
	releases  []map[string]any
	keys      map[string]map[string]any
	// variant is the one workspace image variant.
	variant map[string]any
}

func (s *imagesServer) release(revisionID string, retired bool) {
	n := len(s.releases) + 1
	s.releases = append(s.releases, map[string]any{
		"releaseSetId": fmt.Sprintf("rs-%d", n), "revisionId": revisionID, "channelVersion": n, "retired": retired,
	})
}

func (s *imagesServer) start(t *testing.T) *fakeKindServer {
	t.Helper()
	identity := map[string]any{"resourceId": "img-1", "slug": "tools", "purpose": "worker_runtime"}
	list := func(rows []map[string]any) []any {
		out := []any{}
		for _, r := range rows {
			out = append(out, r)
		}
		return out
	}
	return newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		switch {
		case c.Method == http.MethodGet && c.Path == imagesRoute:
			if len(s.revisions) == 0 {
				writeData(w, []any{})
				return
			}
			writeData(w, []any{identity})
		case c.Method == http.MethodGet && strings.HasSuffix(c.Path, "/history"):
			writeData(w, list(s.releases))
		case c.Method == http.MethodGet && strings.HasSuffix(c.Path, "/revisions"):
			writeData(w, list(s.revisions))
		case c.Method == http.MethodGet && strings.HasSuffix(c.Path, "/workspace-image-variants"):
			writeJSON(w, map[string]any{"variants": []any{s.variant}})
		case c.Method == http.MethodPost && c.Path == imagesRoute+"/boot-revisions":
			rev := map[string]any{
				"revisionId": "rev-1", "resourceId": "img-1", "digest": "sha256:a",
				"boot": map[string]any{"bootImageClass": "common", "withdrawnAt": nil},
			}
			identity["purpose"] = "process_boot"
			s.revisions = []map[string]any{rev}
			writeData(w, map[string]any{"identity": identity, "revision": rev})
		case c.Method == http.MethodPost && c.Path == imagesRoute:
			key := c.Body["idempotencyKey"].(string)
			rev, ok := s.keys[key]
			if !ok {
				rev = map[string]any{
					"revisionId": fmt.Sprintf("rev-%d", len(s.revisions)+1), "resourceId": "img-1",
					"repository": c.Body["repository"], "digest": c.Body["digest"],
					"acknowledgedRelinquishedControls": c.Body["acknowledgedRelinquishedControls"],
				}
				s.keys[key] = rev
				s.revisions = append(s.revisions, rev)
				s.release(rev["revisionId"].(string), false)
			}
			writeData(w, map[string]any{"identity": identity, "revision": rev, "settlement": map[string]any{"outcome": "promoted"}})
		case c.Method == http.MethodPost && strings.HasSuffix(c.Path, "/retire"):
			s.release(s.releases[len(s.releases)-1]["revisionId"].(string), true)
			writeData(w, identity)
		case c.Method == http.MethodPost && strings.HasSuffix(c.Path, "/withdraw"):
			writeData(w, map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func imagePlan(digest string) orgRuntimeImageModel {
	return orgRuntimeImageModel{
		ID: types.StringUnknown(), Slug: types.StringValue("tools"), Repository: types.StringValue("registry.test/tools"),
		Digest: types.StringValue(digest), RegistryCredentialBindingID: types.StringNull(),
		AcknowledgedRelinquishedControls: types.SetValueMust(types.StringType, strList("tool-executed-facts").Elements()),
		RevisionID:                       types.StringUnknown(),
		OrgID:                            types.StringUnknown(),
	}
}

func emptyState(t *testing.T, r resource.Resource) tfsdk.State {
	t.Helper()
	sch := schemaOf(t, r)
	return tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(context.Background()), nil)}
}

func TestOrgRuntimeImageReleasesAgainAndRetires(t *testing.T) {
	ctx := context.Background()
	s := &imagesServer{keys: map[string]map[string]any{}}
	srv := s.start(t)
	r := &orgRuntimeImageResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	sch := schemaOf(t, r)
	planOf := func(m orgRuntimeImageModel) tfsdk.Plan { return tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, m).Raw} }

	created := resource.CreateResponse{State: emptyState(t, r)}
	r.Create(ctx, resource.CreateRequest{Plan: planOf(imagePlan("sha256:a"))}, &created)
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	state := created.State
	for _, digest := range []string{"sha256:b", "sha256:a"} {
		plan := imagePlan(digest)
		plan.ID = types.StringValue("img-1")
		updated := resource.UpdateResponse{State: state}
		r.Update(ctx, resource.UpdateRequest{Plan: planOf(plan), State: state}, &updated)
		if updated.Diagnostics.HasError() {
			t.Fatalf("update: %v", updated.Diagnostics)
		}
		state = updated.State
	}
	var got orgRuntimeImageModel
	state.Get(ctx, &got)
	if got.RevisionID.ValueString() != "rev-3" {
		t.Fatalf("A, B, A must register again: %+v", got)
	}
	read := resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(state.Raw) {
		t.Fatalf("read changed the state: %v", read.Diagnostics)
	}

	taken := resource.CreateResponse{State: emptyState(t, r)}
	r.Create(ctx, resource.CreateRequest{Plan: planOf(imagePlan("sha256:c"))}, &taken)
	if !taken.Diagnostics.HasError() || !strings.Contains(taken.Diagnostics.Errors()[0].Detail(), "import") {
		t.Fatalf("a released image must not be taken: %v", taken.Diagnostics)
	}

	deleted := resource.DeleteResponse{}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &deleted)
	gone := resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, &gone)
	if deleted.Diagnostics.HasError() || !gone.State.Raw.IsNull() {
		t.Fatalf("a retired image must leave the state: %v", deleted.Diagnostics)
	}
}

func TestBootImageSharedWithANewerBuildIsNotWithdrawn(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		builtAt, digest string
		withdrawals     int
	}{
		"same build":           {builtAt: "2026-01-01T00:00:00Z", digest: "sha256:a", withdrawals: 1},
		"newer, another image": {builtAt: "2026-02-01T00:00:00Z", digest: "sha256:b", withdrawals: 1},
		"newer, same image":    {builtAt: "2026-02-01T00:00:00Z", digest: "sha256:a", withdrawals: 0},
	} {
		s := &imagesServer{variant: map[string]any{
			"slug": "tools", "builtAt": tc.builtAt, "registryRef": "registry.test/tools@" + tc.digest,
		}}
		srv := s.start(t)
		r := &orgRuntimeBootImageResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
		state := stateFrom(t, schemaOf(t, r), orgRuntimeBootImageModel{
			ID: types.StringValue("img-1/rev-1"), VariantSlug: types.StringValue("tools"),
			BuiltAt: types.StringValue("2026-01-01T00:00:00Z"), ResourceID: types.StringValue("img-1"),
			RevisionID: types.StringValue("rev-1"), Digest: types.StringValue("sha256:a"),
			BootImageClass: types.StringValue("common"), OrgID: types.StringValue("org-1"),
		})
		resp := resource.DeleteResponse{}
		r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
		if resp.Diagnostics.HasError() || len(srv.called(http.MethodPost)) != tc.withdrawals {
			t.Fatalf("%s: withdrawals = %d, diagnostics = %v", name, len(srv.called(http.MethodPost)), resp.Diagnostics)
		}
	}
}

func TestWorkspaceImageVariantReadsTheBareAnswer(t *testing.T) {
	ctx := context.Background()
	s := &imagesServer{variant: map[string]any{
		"id": "var-1", "slug": "tools", "status": "ready", "builtAt": "2026-01-01T00:00:00Z", "bootImageClass": "common",
	}}
	srv := s.start(t)
	d := &workspaceImageVariantDataSource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	var sr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &sr)
	empty := tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)
	cfg := tfsdk.State{Schema: sr.Schema, Raw: empty}
	cfg.Set(ctx, &workspaceImageVariantModel{
		ID: types.StringNull(), Slug: types.StringValue("tools"), Status: types.StringNull(),
		BuiltAt: types.StringNull(), BootImageClass: types.StringNull(),
	})
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: empty}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: cfg.Raw}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var got workspaceImageVariantModel
	resp.State.Get(ctx, &got)
	if got.ID.ValueString() != "var-1" || got.Status.ValueString() != "ready" ||
		got.BuiltAt.ValueString() != "2026-01-01T00:00:00Z" || got.BootImageClass.ValueString() != "common" {
		t.Fatalf("got = %+v", got)
	}
}

// A body without `variants` is not an empty list: the destroy cannot tell
// whether a newer build shares the revision, so it withdraws nothing.
func TestBootImageIsNotWithdrawnWithoutTheVariants(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		body        map[string]any
		refused     bool
		withdrawals int
	}{
		"no member":   {body: map[string]any{}, refused: true},
		"enveloped":   {body: map[string]any{"data": map[string]any{"variants": []any{}}}, refused: true},
		"null":        {body: map[string]any{"variants": nil}, refused: true},
		"empty array": {body: map[string]any{"variants": []any{}}, withdrawals: 1},
	} {
		srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
			if c.Method == http.MethodGet {
				writeJSON(w, tc.body)
				return
			}
			writeData(w, map[string]any{})
		})
		r := &orgRuntimeBootImageResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
		state := stateFrom(t, schemaOf(t, r), orgRuntimeBootImageModel{
			ID: types.StringValue("img-1/rev-1"), VariantSlug: types.StringValue("tools"),
			BuiltAt: types.StringValue("2026-01-01T00:00:00Z"), ResourceID: types.StringValue("img-1"),
			RevisionID: types.StringValue("rev-1"), Digest: types.StringValue("sha256:a"),
			BootImageClass: types.StringValue("common"), OrgID: types.StringValue("org-1"),
		})
		resp := resource.DeleteResponse{}
		r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
		if resp.Diagnostics.HasError() != tc.refused || len(srv.called(http.MethodPost)) != tc.withdrawals {
			t.Fatalf("%s: withdrawals = %d, diagnostics = %v", name, len(srv.called(http.MethodPost)), resp.Diagnostics)
		}
	}
}

func TestProcessOrgImageLeavesAnotherSelectionAlone(t *testing.T) {
	ctx := context.Background()
	selected := "rev-9"
	srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		switch c.Method {
		case http.MethodGet:
			process := map[string]any{"name": "p"}
			if selected != "" {
				process["orgImage"] = map[string]any{"revisionId": selected}
			}
			writeData(w, process)
		case http.MethodPut:
			selected = c.Body["revisionId"].(string)
			writeData(w, map[string]any{})
		case http.MethodDelete:
			selected = ""
			writeData(w, map[string]any{})
		}
	})
	r := &processOrgImageResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	sch := schemaOf(t, r)
	model := processOrgImageModel{Process: types.StringValue("p"), RevisionID: types.StringValue("rev-1"), ImageClass: types.StringValue("common"), OrgID: types.StringUnknown()}
	plan := tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, model).Raw}

	refused := resource.CreateResponse{State: emptyState(t, r)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &refused)
	if !refused.Diagnostics.HasError() || len(srv.called(http.MethodPut)) != 0 {
		t.Fatalf("another selection must stay: %v", refused.Diagnostics)
	}
	selected = ""
	created := resource.CreateResponse{State: emptyState(t, r)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &created)
	read := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &read)
	if created.Diagnostics.HasError() || !read.State.Raw.Equal(created.State.Raw) {
		t.Fatalf("create and read: %v", created.Diagnostics)
	}
	deleted := resource.DeleteResponse{}
	r.Delete(ctx, resource.DeleteRequest{State: created.State}, &deleted)
	gone := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &gone)
	if deleted.Diagnostics.HasError() || !gone.State.Raw.IsNull() {
		t.Fatalf("delete: %v", deleted.Diagnostics)
	}
}

func TestImagesAreNeverDroppedForBeingAbsent(t *testing.T) {
	ctx := context.Background()
	s := &imagesServer{}
	srv := s.start(t)
	for org, want := range map[string]string{
		"org-1": "does not list",
		"org-2": "another organization",
	} {
		r := &orgRuntimeImageResource{client: client.New(srv.URL, org, "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
		model := imagePlan("sha256:a")
		model.ID, model.RevisionID, model.OrgID = types.StringValue("img-1"), types.StringValue("rev-1"), types.StringValue("org-1")
		state := stateFrom(t, schemaOf(t, r), model)
		resp := resource.ReadResponse{State: state}
		r.Read(ctx, resource.ReadRequest{State: state}, &resp)
		if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
			t.Fatalf("%s: an absent image must stay in state: %v", org, resp.Diagnostics)
		}
		first := resp.Diagnostics.Errors()[0]
		if !strings.Contains(first.Summary()+first.Detail(), want) || !strings.Contains(first.Detail(), org) {
			t.Fatalf("%s: %s: %s", org, first.Summary(), first.Detail())
		}
	}
}

func TestBootImageCreateReadAndImport(t *testing.T) {
	ctx := context.Background()
	s := &imagesServer{variant: map[string]any{
		"slug": "tools", "builtAt": "2026-02-01T00:00:00Z", "registryRef": "registry.test/tools@sha256:a",
	}}
	srv := s.start(t)
	r := &orgRuntimeBootImageResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	sch := schemaOf(t, r)
	unknown := types.StringUnknown()
	plan := orgRuntimeBootImageModel{
		ID: unknown, VariantSlug: types.StringValue("tools"), BuiltAt: types.StringValue("2026-02-01T00:00:00Z"),
		ResourceID: unknown, RevisionID: unknown, Digest: unknown, BootImageClass: unknown, OrgID: unknown,
	}
	created := resource.CreateResponse{State: emptyState(t, r)}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw}}, &created)
	read := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &read)
	if created.Diagnostics.HasError() || read.Diagnostics.HasError() || !read.State.Raw.Equal(created.State.Raw) {
		t.Fatalf("create then read: %v %v", created.Diagnostics, read.Diagnostics)
	}

	imported := resource.ImportStateResponse{State: emptyState(t, r)}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "img-1/rev-1"}, &imported)
	after := resource.ReadResponse{State: imported.State}
	r.Read(ctx, resource.ReadRequest{State: imported.State}, &after)
	var got orgRuntimeBootImageModel
	after.State.Get(ctx, &got)
	if after.Diagnostics.HasError() || !got.BuiltAt.IsNull() || got.VariantSlug.ValueString() != "tools" {
		t.Fatalf("imported = %+v %v", got, after.Diagnostics)
	}
	for builtAt, wantError := range map[string]bool{"2026-02-01T00:00:00Z": false, "2026-03-01T00:00:00Z": true} {
		declared := got
		declared.BuiltAt = types.StringValue(builtAt)
		updated := resource.UpdateResponse{State: after.State}
		r.Update(ctx, resource.UpdateRequest{
			Plan: tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, declared).Raw}, State: after.State,
		}, &updated)
		if updated.Diagnostics.HasError() != wantError || updated.State.Raw.Equal(after.State.Raw) != wantError {
			t.Fatalf("%s: %v", builtAt, updated.Diagnostics)
		}
		if wantError && !strings.Contains(updated.Diagnostics.Errors()[0].Detail(), `built_at = "2026-02-01T00:00:00Z"`) {
			t.Fatalf("the current built_at is not named: %v", updated.Diagnostics)
		}
	}
}

func TestOrgRuntimeImageImport(t *testing.T) {
	ctx := context.Background()
	s := &imagesServer{revisions: []map[string]any{{
		"revisionId": "rev-1", "resourceId": "img-1", "repository": "registry.test/tools", "digest": "sha256:a",
		"acknowledgedRelinquishedControls": []any{"tool-executed-facts"},
	}}}
	s.release("rev-1", false)
	srv := s.start(t)
	r := &orgRuntimeImageResource{client: client.New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)}
	imported := resource.ImportStateResponse{State: emptyState(t, r)}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "img-1"}, &imported)
	read := resource.ReadResponse{State: imported.State}
	r.Read(ctx, resource.ReadRequest{State: imported.State}, &read)
	var got orgRuntimeImageModel
	read.State.Get(ctx, &got)
	if read.Diagnostics.HasError() || got.Slug.ValueString() != "tools" || got.Digest.ValueString() != "sha256:a" {
		t.Fatalf("imported = %+v %v", got, read.Diagnostics)
	}
}

func TestUnrecordedBuildAdvice(t *testing.T) {
	for registryRef, replace := range map[string]bool{"r@sha256:a": false, "r@sha256:b": true} {
		got := unrecordedBuildAdvice("2026-02-01T00:00:00Z", registryRef, "sha256:a")
		if !strings.Contains(got, "2026-02-01T00:00:00Z") || strings.Contains(got, "-replace") != replace ||
			strings.Contains(got, "create_before_destroy") != replace {
			t.Errorf("%s: %s", registryRef, got)
		}
	}
}
