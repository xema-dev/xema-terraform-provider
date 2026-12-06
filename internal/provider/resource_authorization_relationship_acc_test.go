// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const envAccApplicationID = "XEMA_ACC_APPLICATION_ID"

// TestAccAuthorizationRelationshipOrgGuests drives the resource in process
// against a live stack: the provider's endpoint, token and org variables name
// the stack, and the application id names an application of that org.
func TestAccAuthorizationRelationshipOrgGuests(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC is not set: acceptance tests need a live stack")
	}
	var missing []string
	for _, name := range []string{envEndpoint, envToken, envOrg, envAccApplicationID} {
		if os.Getenv(name) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Skipf("acceptance test needs a live stack: %s not set", strings.Join(missing, ", "))
	}

	ctx := context.Background()
	org := os.Getenv(envOrg)
	r := &authorizationRelationshipResource{client: client.New(os.Getenv(envEndpoint), org, os.Getenv(envToken), nil)}
	sch, obj := relationshipSchema(t, r)
	emptyState := func() tfsdk.State { return tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)} }

	plan := relationshipPlan("org-guests", "", "")
	plan.Object.ID = types.StringValue(org + "|" + os.Getenv(envAccApplicationID))
	p := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}

	var ended bool
	read := func(state tfsdk.State) resource.ReadResponse {
		t.Helper()
		resp := resource.ReadResponse{State: state}
		r.Read(ctx, resource.ReadRequest{State: state}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("read: %v", resp.Diagnostics)
		}
		return resp
	}
	del := func(state tfsdk.State) resource.DeleteResponse {
		resp := resource.DeleteResponse{State: state}
		r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
		return resp
	}

	// 1. Create.
	created := resource.CreateResponse{State: emptyState()}
	r.Create(ctx, resource.CreateRequest{Plan: p}, &created)
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	t.Cleanup(func() {
		if !ended {
			_ = del(created.State)
		}
	})

	// 2. The computed attributes are set.
	var got authorizationRelationshipModel
	if diags := created.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() == "" || got.AssignedBy.ValueString() == "" || got.AssignedAt.ValueString() == "" {
		t.Fatalf("id, assigned_by and assigned_at must be set: %#v", got)
	}

	// 3. A read gives the same state.
	refreshed := read(created.State)
	if !refreshed.State.Raw.Equal(created.State.Raw) {
		t.Errorf("read changed the state:\n%v\n%v", created.State.Raw, refreshed.State.Raw)
	}

	// 4. An import by id and a read give the same state.
	imported := resource.ImportStateResponse{State: emptyState()}
	r.ImportState(ctx, resource.ImportStateRequest{ID: got.ID.ValueString()}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatalf("import: %v", imported.Diagnostics)
	}
	if after := read(imported.State); !after.State.Raw.Equal(created.State.Raw) {
		t.Errorf("import then read differs from the created state:\n%v\n%v", created.State.Raw, after.State.Raw)
	}

	// 5. A second create is refused as already existing.
	second := resource.CreateResponse{State: emptyState()}
	r.Create(ctx, resource.CreateRequest{Plan: p}, &second)
	if !second.Diagnostics.HasError() {
		t.Fatal("a second create must be refused")
	}
	if d := second.Diagnostics.Errors()[0].Detail(); !strings.Contains(d, relationshipAlreadyExistsCode) {
		t.Errorf("second create detail = %q", d)
	}

	// 6. Delete; a read then drops it from state.
	if resp := del(created.State); resp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", resp.Diagnostics)
	}
	ended = true
	if gone := read(created.State); !gone.State.Raw.IsNull() {
		t.Error("an ended assignment must be removed from state")
	}

	// 7. A second delete succeeds.
	if resp := del(created.State); resp.Diagnostics.HasError() {
		t.Errorf("second delete: %v", resp.Diagnostics)
	}
}
