// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

func TestAuthorizationRelationshipDataSourceReadsOneByID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/control-plane/resources/authorization-relationship/rel-1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeData(w, map[string]any{
			"kind": "authorization-relationship", "physicalId": "rel-1",
			"spec": map[string]any{
				"object":   map[string]any{"type": "app-platform_application", "id": "org-1|app-1"},
				"relation": "granted_user",
				"subject":  map[string]any{"kind": "team", "teamId": "team-1"},
			},
			"status": map[string]any{"assignedBy": "user-9", "assignedAt": "2026-12-01T00:00:00Z"},
		})
	}))
	t.Cleanup(srv.Close)

	d := &authorizationRelationshipDataSource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	var sr datasource.SchemaResponse
	d.Schema(context.Background(), datasource.SchemaRequest{}, &sr)
	if sr.Diagnostics.HasError() {
		t.Fatal(sr.Diagnostics)
	}
	obj := sr.Schema.Type().TerraformType(context.Background()).(tftypes.Object)
	cfg := map[string]tftypes.Value{}
	for name, typ := range obj.AttributeTypes {
		cfg[name] = tftypes.NewValue(typ, nil)
	}
	cfg["id"] = tfStr("rel-1")
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	d.Read(context.Background(), datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(obj, cfg)}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var got authorizationRelationshipModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.ID.ValueString() != "rel-1" || got.Relation.ValueString() != "granted_user" ||
		got.Object.ID.ValueString() != "org-1|app-1" || got.Subject.Kind.ValueString() != "team" ||
		got.Subject.Ref.ValueString() != "team-1" || got.AssignedBy.ValueString() != "user-9" || !got.ExpiresAt.IsNull() {
		t.Fatalf("state = %+v", got)
	}
}
