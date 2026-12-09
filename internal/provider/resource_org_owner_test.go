// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

var orgOwnerType = tftypes.Object{AttributeTypes: map[string]tftypes.Type{"email": tftypes.String}}

const ownerTestEmail = "first@example.test"

// ownerFixture serves the installation org routes, records each write body and
// answers a create with the configured owner outcome.
type ownerFixture struct {
	createBody map[string]any
	updateBody map[string]any
	answer     *client.OrgOwnerOutcome
}

func (f *ownerFixture) serve(t *testing.T) *httptest.Server {
	t.Helper()
	spec := map[string]any{"name": "acme", "displayName": "Acme"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		switch r.Method {
		case http.MethodPost:
			f.createBody = body
			writeData(w, client.Handle{Kind: "org", PhysicalID: "org-new", ManagedKey: "acme", Owner: f.answer})
		case http.MethodPut, http.MethodPatch:
			f.updateBody = body
			writeData(w, client.Resource{Kind: "org", PhysicalID: "org-new", Spec: spec})
		default:
			writeData(w, client.Resource{Kind: "org", PhysicalID: "org-new", Spec: spec})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func ownerValue(email string) tftypes.Value {
	if email == "" {
		return tftypes.NewValue(orgOwnerType, nil)
	}
	return tftypes.NewValue(orgOwnerType, map[string]tftypes.Value{"email": tftypes.NewValue(tftypes.String, email)})
}

func orgValues(id tftypes.Value, owner tftypes.Value) map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"id":           id,
		"name":         tftypes.NewValue(tftypes.String, "acme"),
		"display_name": tftypes.NewValue(tftypes.String, "Acme"),
		"domain":       tftypes.NewValue(tftypes.String, nil),
		"metadata":     tftypes.NewValue(tftypes.String, nil),
		"owner":        owner,
	}
}

func newOwnerOrgResource(t *testing.T, url string) (resource.Resource, resource.SchemaResponse) {
	t.Helper()
	cfgResp := configureProvider(t, url, noOrg)
	if cfgResp.Diagnostics.HasError() {
		t.Fatalf("configure: %v", cfgResp.Diagnostics)
	}
	ctx := context.Background()
	r := NewOrgResource()
	r.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: cfgResp.ResourceData}, &resource.ConfigureResponse{})
	var sch resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sch)
	return r, sch
}

// createOrg runs Create and returns its diagnostics and the owner email left in state.
func createOrg(t *testing.T, f *ownerFixture, email string) (diag.Diagnostics, string) {
	t.Helper()
	r, sch := newOwnerOrgResource(t, f.serve(t).URL)
	ctx := context.Background()
	typ := sch.Schema.Type().TerraformType(ctx)
	plan := tfsdk.Plan{Schema: sch.Schema, Raw: tftypes.NewValue(typ, orgValues(tftypes.NewValue(tftypes.String, tftypes.UnknownValue), ownerValue(email)))}
	resp := &resource.CreateResponse{State: tfsdk.State{Schema: sch.Schema, Raw: tftypes.NewValue(typ, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	var got string
	resp.State.GetAttribute(ctx, pathOf("owner").AtName("email"), &got)
	return resp.Diagnostics, got
}

func TestOrgCreateSendsOwner(t *testing.T) {
	f := &ownerFixture{answer: &client.OrgOwnerOutcome{Outcome: "member"}}
	diags, got := createOrg(t, f, ownerTestEmail)
	if diags.HasError() || len(diags.Warnings()) != 0 || got != ownerTestEmail {
		t.Fatalf("member outcome must be clean and keep the owner: %v", diags)
	}
	spec, _ := f.createBody["spec"].(map[string]any)
	owner, _ := spec["owner"].(map[string]any)
	if owner["email"] != ownerTestEmail {
		t.Fatalf("create spec.owner = %v, want the email", spec["owner"])
	}
}

func TestOrgCreateWithoutOwnerSendsNoOwnerKey(t *testing.T) {
	f := &ownerFixture{}
	if diags, _ := createOrg(t, f, ""); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	spec, _ := f.createBody["spec"].(map[string]any)
	if _, has := spec["owner"]; has {
		t.Fatalf("create without owner sent one: %v", spec)
	}
}

func TestOrgCreateWarnsWhenInvitationNotDelivered(t *testing.T) {
	cases := map[string]*client.OrgOwnerOutcome{
		"not sent":    {Outcome: "invited", Delivery: &client.OrgOwnerDelivery{Outcome: "NOT_SENT", Reason: "mail_disabled"}},
		"no delivery": {Outcome: "invited"},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			diags, _ := createOrg(t, &ownerFixture{answer: answer}, ownerTestEmail)
			if diags.HasError() || len(diags.Warnings()) != 1 {
				t.Fatalf("want exactly one warning: %v", diags)
			}
			w := diags.Warnings()[0]
			text := w.Summary() + w.Detail()
			if !strings.Contains(w.Detail(), "re-delivered by an org administrator") || strings.Contains(text, ownerTestEmail) {
				t.Errorf("warning must explain re-delivery and never name the email: %q", text)
			}
			if name == "not sent" && !strings.Contains(w.Detail(), "NOT_SENT (mail_disabled)") {
				t.Errorf("warning must name the delivery outcome and reason: %q", w.Detail())
			}
		})
	}
}

func TestOrgCreateWarnsWhenServerDoesNotConfirmOwner(t *testing.T) {
	diags, got := createOrg(t, &ownerFixture{}, ownerTestEmail)
	if diags.HasError() || len(diags.Warnings()) != 1 {
		t.Fatalf("want exactly one warning and no error: %v", diags)
	}
	w := diags.Warnings()[0]
	if !strings.Contains(w.Detail(), "did not confirm the declared owner") || strings.Contains(w.Summary()+w.Detail(), ownerTestEmail) {
		t.Errorf("warning must say the owner was not confirmed and never name the email: %q", w.Detail())
	}
	// The planned owner stays in state (null would be an inconsistent result after
	// apply). The private-state flag that repeats the warning on Read is set only
	// inside the framework, whose private state tests cannot build.
	if got != ownerTestEmail {
		t.Errorf("state owner must equal the plan, got %q", got)
	}
}

func TestOrgCreateInvitedAndSentIsClean(t *testing.T) {
	answer := &client.OrgOwnerOutcome{Outcome: "invited", Delivery: &client.OrgOwnerDelivery{Outcome: "SENT"}}
	if diags, _ := createOrg(t, &ownerFixture{answer: answer}, ownerTestEmail); diags.HasError() || len(diags.Warnings()) != 0 {
		t.Fatalf("a sent invitation must be clean: %v", diags)
	}
}

func TestOrgUpdateNeverSendsOwnerAndWarnsOnChange(t *testing.T) {
	f := &ownerFixture{}
	r, sch := newOwnerOrgResource(t, f.serve(t).URL)
	ctx := context.Background()
	typ := sch.Schema.Type().TerraformType(ctx)
	id := tftypes.NewValue(tftypes.String, "org-new")

	cases := map[string]struct {
		state, plan string
		warns       int
	}{
		"changed": {"old@example.test", ownerTestEmail, 1},
		"removed": {ownerTestEmail, "", 1},
		"added":   {"", ownerTestEmail, 1},
		"same":    {ownerTestEmail, ownerTestEmail, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f.updateBody = nil
			state := tfsdk.State{Schema: sch.Schema, Raw: tftypes.NewValue(typ, orgValues(id, ownerValue(c.state)))}
			plan := tfsdk.Plan{Schema: sch.Schema, Raw: tftypes.NewValue(typ, orgValues(id, ownerValue(c.plan)))}
			resp := &resource.UpdateResponse{State: state}
			r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("update: %v", resp.Diagnostics)
			}
			if len(resp.Diagnostics.Warnings()) != c.warns {
				t.Errorf("warnings = %d, want %d: %v", len(resp.Diagnostics.Warnings()), c.warns, resp.Diagnostics)
			}
			if spec, _ := f.updateBody["spec"].(map[string]any); spec == nil {
				t.Fatalf("update sent no spec: %v", f.updateBody)
			} else if _, has := spec["owner"]; has {
				t.Errorf("update must never send owner: %v", spec)
			}
			var got string
			resp.State.GetAttribute(ctx, pathOf("owner").AtName("email"), &got)
			if got != c.plan {
				t.Errorf("state owner email = %q, want the planned %q", got, c.plan)
			}
		})
	}
}

func TestOrgOwnerEmailValidator(t *testing.T) {
	for value, ok := range map[string]bool{
		"a@b.test": true, "": false, "no-at": false, "@b.test": false, "a@": false, "a b@c.test": false,
	} {
		var resp validator.StringResponse
		ownerEmailValidator{}.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("email"), ConfigValue: types.StringValue(value)}, &resp)
		if got := !resp.Diagnostics.HasError(); got != ok {
			t.Errorf("%q valid = %v, want %v", value, got, ok)
		}
	}
}
