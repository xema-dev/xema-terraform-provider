// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// A live binding reads its non-secret fields; a revoked one refuses and sets no
// state, so a revoked credential is never wired into a connection.
func TestConnectorCredentialBindingDataSourceRefusesRevoked(t *testing.T) {
	ctx := context.Background()
	for name, state := range map[string]string{"live": "active", "revoked": "revoked"} {
		t.Run(name, func(t *testing.T) {
			srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
				writeData(w, map[string]any{"kind": "credential-binding", "physicalId": "cb-9",
					"spec": map[string]any{
						"scopeTier": "org", "connector": "example-erp", "credentialKind": "basic",
						"credentialFields": map[string]any{"username": "svc-xema"},
						"secretFields":     map[string]any{"password": "must-not-surface"},
					},
					"status": map[string]any{"state": state, "version": 1}})
			})
			d := &connectorCredentialBindingDataSource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
			var sr datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &sr)
			cfgState := tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)}
			cfgState.Set(ctx, &connectorCredentialBindingDataModel{
				ID:                  types.StringValue("cb-9"),
				ScopeTier:           types.StringNull(),
				Connector:           types.StringNull(),
				CredentialKind:      types.StringNull(),
				CredentialFields:    types.MapNull(types.StringType),
				AllowedCapabilities: types.ListNull(types.StringType),
				AllowedActions:      types.ListNull(types.StringType),
				AllowedResources:    types.ListNull(types.StringType),
				Version:             types.Int64Null(),
			})
			resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)}}
			d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: cfgState.Raw}}, &resp)
			if name == "revoked" {
				if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
					t.Fatalf("a revoked binding must refuse and set no state: %v", resp.Diagnostics)
				}
				return
			}
			if resp.Diagnostics.HasError() {
				t.Fatalf("read: %v", resp.Diagnostics)
			}
			var got connectorCredentialBindingDataModel
			resp.State.Get(ctx, &got)
			if got.Connector.ValueString() != "example-erp" || got.CredentialKind.ValueString() != "basic" {
				t.Errorf("got = %+v", got)
			}
		})
	}
}
