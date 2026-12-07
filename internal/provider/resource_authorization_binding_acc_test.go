// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// The live platform the named-role acceptance test runs against. It runs only with TF_ACC set and every
// variable given; it binds, asks the PDP, and ends the binding it made.
//
//	XEMA_ENDPOINT, XEMA_API_BASE_URL, XEMA_ORG, XEMA_TOKEN  the provider's own settings (an org administrator's token)
//	XEMA_ACC_ROLE_NAME                                      an installed biome's role, `<domain>:<role>`
//	XEMA_ACC_PRINCIPAL_KIND, XEMA_ACC_PRINCIPAL_REF         who is bound (for example `subject`, `user:<id>`)
//	XEMA_ACC_SUBJECT_TYPE, XEMA_ACC_SUBJECT_ID              that principal as an AuthZEN subject
//	XEMA_ACC_ACTION, XEMA_ACC_RESOURCE_TYPE, XEMA_ACC_RESOURCE_ID
//	                                                        an access the role grants and the subject holds by nothing else
var accNamedRoleEnv = []string{
	envEndpoint, envAPIBaseURL, envOrg, envToken,
	"XEMA_ACC_ROLE_NAME", "XEMA_ACC_PRINCIPAL_KIND", "XEMA_ACC_PRINCIPAL_REF",
	"XEMA_ACC_SUBJECT_TYPE", "XEMA_ACC_SUBJECT_ID", "XEMA_ACC_ACTION", "XEMA_ACC_RESOURCE_TYPE", "XEMA_ACC_RESOURCE_ID",
}

// accPDPSettle bounds how long the PDP may take to reflect a written or ended binding.
const accPDPSettle = 60 * time.Second

func accEnv(t *testing.T) map[string]string {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test: set TF_ACC and the XEMA_ACC_* variables to run it against a live platform")
	}
	env := map[string]string{}
	var missing []string
	for _, name := range accNamedRoleEnv {
		if env[name] = os.Getenv(name); env[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Skipf("acceptance test: %s not set", strings.Join(missing, ", "))
	}
	return env
}

// accEvaluate is the PDP's verdict on the configured access (POST /authorization-api/bff/org-admin/authorization/evaluation).
func accEvaluate(t *testing.T, env map[string]string) bool {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"subject":  map[string]any{"type": env["XEMA_ACC_SUBJECT_TYPE"], "id": env["XEMA_ACC_SUBJECT_ID"]},
		"action":   map[string]any{"name": env["XEMA_ACC_ACTION"]},
		"resource": map[string]any{"type": env["XEMA_ACC_RESOURCE_TYPE"], "id": env["XEMA_ACC_RESOURCE_ID"]},
	})
	url := strings.TrimRight(env[envAPIBaseURL], "/") + "/authorization-api/bff/org-admin/authorization/evaluation"
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("evaluation request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+env[envToken])
	req.Header.Set("X-Xema-Org-Id", env[envOrg])
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("evaluation: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Data struct {
			Decision bool `json:"decision"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("evaluation answered %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("evaluation body: %v", err)
	}
	return out.Data.Decision
}

// accAwaitDecision waits for the PDP to answer want, failing after accPDPSettle.
func accAwaitDecision(t *testing.T, env map[string]string, want bool, why string) {
	t.Helper()
	deadline := time.Now().Add(accPDPSettle)
	for {
		if accEvaluate(t, env) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the PDP did not answer %v within %s: %s", want, accPDPSettle, why)
		}
		time.Sleep(2 * time.Second)
	}
}

// TestAccAuthorizationBindingNamedRoleIsHonouredByThePDP binds the configured principal to an installed biome's
// role by its name, as a plan and an apply do, and asks the PDP: denied before, allowed while the binding stands,
// denied after it ends. A plan naming a role of the same biome that no installed biome offers fails, naming both.
func TestAccAuthorizationBindingNamedRoleIsHonouredByThePDP(t *testing.T) {
	env := accEnv(t)
	ctx := context.Background()
	c := client.New(env[envEndpoint], env[envOrg], env[envToken], nil).WithAPIBaseURL(env[envAPIBaseURL])
	r := &authorizationBindingResource{client: c}
	roleName := env["XEMA_ACC_ROLE_NAME"]
	domain, _, _ := strings.Cut(roleName, ":")

	unknownRole := fmt.Sprintf("%s:acc-no-such-role-%d", domain, time.Now().Unix())
	resp := modifyBindingPlan(t, r, nil, namedPlan("unused", unknownRole), false)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("a plan naming %s must fail", unknownRole)
	}
	if d := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(d, domain) || !strings.Contains(d, strings.TrimPrefix(unknownRole, domain+":")) {
		t.Errorf("the plan's error must name the biome and the role: %q", d)
	}

	plan := namedPlan(env["XEMA_ACC_PRINCIPAL_REF"], roleName)
	plan.Principal.Kind = types.StringValue(env["XEMA_ACC_PRINCIPAL_KIND"])
	if resp := modifyBindingPlan(t, r, nil, plan, false); resp.Diagnostics.HasError() {
		t.Fatalf("a plan naming the installed role %s must pass: %v", roleName, resp.Diagnostics)
	}

	if accEvaluate(t, env) {
		t.Fatal("the subject already holds the access without the binding: configure an access only the role grants")
	}

	sch, obj := bindingSchema(t, r)
	p := tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(obj, nil)}
	if diags := p.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	created := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: p}, &created)
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	t.Cleanup(func() {
		var del resource.DeleteResponse
		r.Delete(ctx, resource.DeleteRequest{State: created.State}, &del)
		if del.Diagnostics.HasError() {
			t.Errorf("end the binding: %v", del.Diagnostics)
		}
	})
	var state authorizationBindingModel
	_ = created.State.Get(ctx, &state)
	if state.RoleName.ValueString() != roleName || state.TargetKind.ValueString() != bindingTargetNamed {
		t.Fatalf("the binding must read back as the name: %#v", state)
	}

	accAwaitDecision(t, env, true, "the binding of "+roleName+" must grant the access")

	var del resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: created.State}, &del)
	if del.Diagnostics.HasError() {
		t.Fatalf("end the binding: %v", del.Diagnostics)
	}
	accAwaitDecision(t, env, false, "the ended binding must grant nothing")
}
