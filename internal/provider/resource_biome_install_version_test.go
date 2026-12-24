// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const versionRoutes = "/biome-host-api/biome-lifecycle/installations/inst-1/"

type biomeVersionServer struct {
	*httptest.Server
	// versionControl is the row's block; nil is a server that states none.
	versionControl map[string]any
	// writes are the version writes, as "METHOD choice body".
	writes []string
	// rowReads counts reads of the Biome Host row.
	rowReads int
	// clearRefusal, when set, is the code a channel clear is refused with.
	clearRefusal string
}

func fakeBiomeVersionServer(t *testing.T, versionControl map[string]any) *biomeVersionServer {
	t.Helper()
	fake := &biomeVersionServer{versionControl: versionControl}
	controlPlane := fakeBiomeInstallControlPlane(t)
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/biome-host-api/org-biome-installations/inst-1" && r.Method == http.MethodGet {
			fake.rowReads++
			row := map[string]any{"id": "inst-1"}
			if fake.versionControl != nil {
				row["versionControl"] = fake.versionControl
			}
			writeData(w, row)
			return
		}
		choice, isWrite := strings.CutPrefix(r.URL.Path, versionRoutes)
		if !isWrite {
			controlPlane.Config.Handler.ServeHTTP(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		fake.writes = append(fake.writes, strings.TrimSpace(r.Method+" "+choice+" "+string(body)))
		if choice == "channel" && r.Method == http.MethodDelete && fake.clearRefusal != "" {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": fake.clearRefusal, "message": "refused"})
			return
		}
		if choice == "pin" {
			if r.Method == http.MethodDelete {
				fake.versionControl["pin"] = nil
			} else {
				fake.versionControl["pin"] = map[string]any{"digest": "sha256:aaaa"}
			}
		}
		writeData(w, map[string]any{"installationId": "inst-1"})
	}))
	t.Cleanup(fake.Close)
	return fake
}

func versionBlock() map[string]any {
	return map[string]any{
		"movesWith": "lane", "channel": "stable", "declaredChannel": "stable",
		"follow": "stopped", "updateMode": nil, "actions": []any{},
	}
}

func (s *biomeVersionServer) resource() *biomeInstallResource {
	c := client.New(s.URL, "org-1", "tok", s.Client()).WithAPIBaseURL(s.URL)
	return &biomeInstallResource{client: c}
}

// versionPlan is a planned install whose version attributes are those of set.
func versionPlan(obj tftypes.Object, set map[string]tftypes.Value) tftypes.Value {
	var vals map[string]tftypes.Value
	if err := biomeInstallPlan(obj, "inst-1", nil).As(&vals); err != nil {
		panic(err)
	}
	for name, value := range set {
		vals[name] = value
	}
	return tftypes.NewValue(obj, vals)
}

func stringAttr(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }

func boolAttr(v any) tftypes.Value { return tftypes.NewValue(tftypes.Bool, v) }

// applyInstall creates (no prior) or updates (prior) the install.
func applyInstall(t *testing.T, r *biomeInstallResource, prior, set map[string]tftypes.Value) (tfsdk.State, diag.Diagnostics) {
	t.Helper()
	sch, obj := biomeInstallSchema(t, r)
	plan := tfsdk.Plan{Schema: sch, Raw: versionPlan(obj, set)}
	if prior == nil {
		resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
		r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
		return resp.State, resp.Diagnostics
	}
	state := tfsdk.State{Schema: sch, Raw: versionPlan(obj, prior)}
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: state}, &resp)
	return resp.State, resp.Diagnostics
}

// refresh creates the install on the control plane, then reads it with a state
// holding the version attributes of set.
func refresh(t *testing.T, r *biomeInstallResource, set map[string]tftypes.Value) biomeInstallModel {
	t.Helper()
	if _, diags := applyInstall(t, r, nil, nil); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	sch, obj := biomeInstallSchema(t, r)
	state := tfsdk.State{Schema: sch, Raw: versionPlan(obj, set)}
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	return stateAccept(t, resp.State)
}

func TestBiomeInstallChannelChosenByAPersonIsNotDrift(t *testing.T) {
	block := versionBlock()
	block["channel"] = "beta"
	fake := fakeBiomeVersionServer(t, block)
	set := map[string]tftypes.Value{"channel": stringAttr("stable")}
	got := refresh(t, fake.resource(), set)
	if got.Channel.ValueString() != "stable" || got.DeclaredChannel.ValueString() != "stable" {
		t.Errorf("channel = %v, declared_channel = %v, want stable stable", got.Channel, got.DeclaredChannel)
	}
	if _, diags := applyInstall(t, fake.resource(), set, set); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	if len(fake.writes) != 0 {
		t.Errorf("an unchanged channel was written: %v", fake.writes)
	}
}

func TestBiomeInstallChannelIsWrittenOnChangeAndWarnsWhenItDiffersFromTheDeclaredOne(t *testing.T) {
	fake := fakeBiomeVersionServer(t, versionBlock())
	state, diags := applyInstall(t, fake.resource(), nil, map[string]tftypes.Value{"channel": stringAttr("beta")})
	if diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if want := []string{`PUT channel {"channel":"beta"}`}; !slices.Equal(fake.writes, want) {
		t.Errorf("writes = %v, want %v", fake.writes, want)
	}
	if got := stateAccept(t, state); got.DeclaredChannel.ValueString() != "stable" || got.Channel.ValueString() != "beta" {
		t.Errorf("state = %#v", got)
	}
	if diags.WarningsCount() != 1 {
		t.Errorf("want the declared-channel warning, got %v", diags)
	}
}

func TestBiomeInstallRemovedChannelClearsTheChoice(t *testing.T) {
	for name, refusal := range map[string]string{"declared": "", "no declaration": client.CodeNoDeclaredChannel} {
		t.Run(name, func(t *testing.T) {
			fake := fakeBiomeVersionServer(t, versionBlock())
			fake.clearRefusal = refusal
			if _, diags := applyInstall(t, fake.resource(), nil, nil); diags.HasError() {
				t.Fatalf("create: %v", diags)
			}
			_, diags := applyInstall(t, fake.resource(), map[string]tftypes.Value{"channel": stringAttr("beta")}, nil)
			if diags.HasError() {
				t.Fatalf("update: %v", diags)
			}
			if want := []string{"DELETE channel"}; !slices.Equal(fake.writes, want) {
				t.Errorf("writes = %v, want %v", fake.writes, want)
			}
			if kept := diags.WarningsCount() == 1; kept != (refusal != "") {
				t.Errorf("warnings = %v", diags)
			}
		})
	}
}

func TestBiomeInstallAbsentAttributesNeverReachBiomeHost(t *testing.T) {
	fake := fakeBiomeVersionServer(t, versionBlock())
	got := refresh(t, fake.resource(), nil)
	if _, diags := applyInstall(t, fake.resource(), map[string]tftypes.Value{}, nil); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	if fake.rowReads != 0 || len(fake.writes) != 0 {
		t.Errorf("rowReads = %d, writes = %v, want none", fake.rowReads, fake.writes)
	}
	if got.managesVersion() || !got.DeclaredChannel.IsNull() || !got.PinDigest.IsNull() {
		t.Errorf("an unmanaged install holds version values: %#v", got.biomeInstallVersionModel)
	}
}

func TestBiomeInstallNullUpdateMode(t *testing.T) {
	fake := fakeBiomeVersionServer(t, versionBlock())
	if got := refresh(t, fake.resource(), map[string]tftypes.Value{"follow": boolAttr(false)}); !got.UpdateMode.IsNull() {
		t.Errorf("an unstated update_mode was read: %v", got.UpdateMode)
	}
	// Stated here and cleared elsewhere: the null is drift.
	got := refresh(t, fake.resource(), map[string]tftypes.Value{"update_mode": stringAttr("manual")})
	if !got.UpdateMode.IsNull() {
		t.Errorf("update_mode = %v, want null", got.UpdateMode)
	}
}

func TestBiomeInstallStatedChoicesDrift(t *testing.T) {
	block := versionBlock()
	block["follow"] = "following"
	block["updateMode"] = "auto"
	fake := fakeBiomeVersionServer(t, block)
	got := refresh(t, fake.resource(), map[string]tftypes.Value{
		"follow": boolAttr(false), "update_mode": stringAttr("manual"), "pinned": boolAttr(true), "pin_digest": stringAttr("sha256:bbbb"),
	})
	if !got.Follow.ValueBool() || got.UpdateMode.ValueString() != "auto" || got.Pinned.ValueBool() || !got.PinDigest.IsNull() {
		t.Errorf("state = %#v", got.biomeInstallVersionModel)
	}
}

func TestBiomeInstallPinReportsTheDigestAndUnpinsBeforeFollowing(t *testing.T) {
	fake := fakeBiomeVersionServer(t, versionBlock())
	state, diags := applyInstall(t, fake.resource(), nil, map[string]tftypes.Value{
		"pinned": boolAttr(true), "pin_digest": stringAttr(tftypes.UnknownValue),
	})
	if diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if got := stateAccept(t, state); got.PinDigest.ValueString() != "sha256:aaaa" {
		t.Errorf("pin_digest = %v, want the serving release's", got.PinDigest)
	}
	fake.writes = nil
	prior := map[string]tftypes.Value{"pinned": boolAttr(true), "pin_digest": stringAttr("sha256:aaaa")}
	if _, diags := applyInstall(t, fake.resource(), prior, map[string]tftypes.Value{"pinned": boolAttr(false), "follow": boolAttr(true)}); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	if want := []string{"DELETE pin", "PUT follow"}; !slices.Equal(fake.writes, want) {
		t.Errorf("writes = %v, want %v", fake.writes, want)
	}
}

// A server with no `versionControl` (older, or a token that is not a person's
// own) is written nothing; the install is kept, and a refresh keeps the state.
func TestBiomeInstallServerWithoutVersionControl(t *testing.T) {
	fake := fakeBiomeVersionServer(t, nil)
	set := map[string]tftypes.Value{"channel": stringAttr("stable"), "follow": boolAttr(true)}
	state, diags := applyInstall(t, fake.resource(), nil, set)
	if d := onlyError(t, diags); d.Summary() != "Version control is not available" {
		t.Errorf("diagnostic = %s: %s", d.Summary(), d.Detail())
	}
	if len(fake.writes) != 0 {
		t.Errorf("writes = %v, want none", fake.writes)
	}
	if got := stateAccept(t, state); got.ID.ValueString() != "inst-1" || got.managesVersion() {
		t.Errorf("state = %#v, want the install with no choices", got)
	}
	got := refresh(t, fake.resource(), set)
	if got.Channel.ValueString() != "stable" || !got.Follow.ValueBool() {
		t.Errorf("an absent block changed the state: %#v", got.biomeInstallVersionModel)
	}
}

func TestBiomeInstallValidateConfigRefusesContradictions(t *testing.T) {
	for name, set := range map[string]map[string]tftypes.Value{
		"follow a pinned install": {"pinned": boolAttr(true), "follow": boolAttr(true)},
		"digest without a pin":    {"pin_digest": stringAttr("sha256:aaaa")},
	} {
		t.Run(name, func(t *testing.T) {
			r := &biomeInstallResource{}
			sch, obj := biomeInstallSchema(t, r)
			var resp resource.ValidateConfigResponse
			r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{
				Config: tfsdk.Config{Schema: sch, Raw: versionPlan(obj, set)},
			}, &resp)
			onlyError(t, resp.Diagnostics)
		})
	}
}
