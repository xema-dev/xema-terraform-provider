// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

func refuseRead(w http.ResponseWriter) {
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAVAILABLE", "message": "try later"})
}

// A create that can answer with an existing object saves nothing before the
// read: a tainted object would be deleted by the next apply.
func TestCreateThatMayAnswerAnExistingObjectSavesNothingWhenTheReadFails(t *testing.T) {
	for name, newResource := range map[string]func(*client.Client) resource.Resource{
		"directory binding": func(c *client.Client) resource.Resource { return &directoryBindingResource{client: c} },
		"guardrail":         func(c *client.Client) resource.Resource { return &guardrailResource{client: c} },
		"biome install":     func(c *client.Client) resource.Resource { return &biomeInstallResource{client: c} },
		"space":             func(c *client.Client) resource.Resource { return &spaceResource{client: c} },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			written, read := false, false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if req.Method == http.MethodPost {
					written = true
					writeData(w, map[string]any{"physicalId": "held-1"})
					return
				}
				read = true
				refuseRead(w)
			}))
			t.Cleanup(srv.Close)

			r := newResource(client.New(srv.URL, "org-1", "tok", srv.Client()))
			var sr resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &sr)
			obj := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
			values := map[string]tftypes.Value{}
			for attribute, typ := range obj.AttributeTypes {
				values[attribute] = tftypes.NewValue(typ, nil)
			}
			values["id"] = tfUnknown()

			resp := resource.CreateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
			r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: sr.Schema, Raw: tftypes.NewValue(obj, values)}}, &resp)
			if !written || !read || !resp.Diagnostics.HasError() {
				t.Fatalf("written = %v, read = %v, diags = %v", written, read, resp.Diagnostics)
			}
			if !resp.State.Raw.IsNull() {
				t.Fatalf("the object was saved: %v", resp.State.Raw)
			}
		})
	}
}
