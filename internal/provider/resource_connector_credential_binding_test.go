// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

func connectorBindingModel(version string) connectorCredentialBindingModel {
	return connectorCredentialBindingModel{
		ID:                  types.StringValue("cb-9"),
		ScopeTier:           types.StringValue("org"),
		Connector:           types.StringValue("example-erp"),
		CredentialKind:      types.StringValue("basic"),
		CredentialFields:    types.MapValueMust(types.StringType, map[string]attr.Value{"username": types.StringValue("svc-xema")}),
		SecretFields:        types.MapNull(types.StringType),
		SecretVersion:       types.StringValue(version),
		AllowedCapabilities: types.ListNull(types.StringType),
		AllowedActions:      types.ListNull(types.StringType),
		AllowedResources:    types.ListNull(types.StringType),
		Version:             types.Int64Value(1),
	}
}

func secretMap(password string) types.Map {
	return types.MapValueMust(types.StringType, map[string]attr.Value{"password": types.StringValue(password)})
}

func TestConnectorCredentialBindingSchemaShape(t *testing.T) {
	sch := schemaOf(t, NewConnectorCredentialBindingResource())
	if !sch.Attributes["secret_fields"].IsSensitive() {
		t.Error("`secret_fields` must be sensitive")
	}
	if !sch.Attributes["secret_fields"].IsWriteOnly() {
		t.Error("`secret_fields` must be write-only: never in plan or state")
	}
	for _, name := range []string{"scope_tier", "connector", "credential_kind", "credential_fields", "secret_version",
		"allowed_capabilities", "allowed_actions", "allowed_resources", "id", "version"} {
		if _, ok := sch.Attributes[name]; !ok {
			t.Errorf("schema is missing %s", name)
		}
	}
}

func TestConnectorCredentialBindingSpecSendsTheSecretOnlyWhenAsked(t *testing.T) {
	m := connectorBindingModel("v1")
	m.SecretFields = secretMap("fake-secret")
	without := m.toSpec(false)
	if _, ok := without["secretFields"]; ok {
		t.Error("secretFields must not be sent when withSecret is false")
	}
	with := m.toSpec(true)
	if got, _ := with["secretFields"].(map[string]any); got["password"] != "fake-secret" {
		t.Errorf("secretFields = %v", with["secretFields"])
	}
	for _, spec := range []map[string]any{without, with} {
		if spec["bindingKind"] != "connection" || spec["connector"] != "example-erp" ||
			spec["credentialKind"] != "basic" || spec["scopeTier"] != "org" {
			t.Errorf("identity fields = %v", spec)
		}
		if f, _ := spec["credentialFields"].(map[string]any); f["username"] != "svc-xema" {
			t.Errorf("credentialFields = %v", spec["credentialFields"])
		}
		if _, ok := spec["allowedActions"]; ok {
			t.Error("an unset allow-list must be omitted")
		}
	}
}

func TestConnectorCredentialBindingReadbackNeverSetsASecret(t *testing.T) {
	m := connectorBindingModel("v1")
	m.applyReadback(&client.Resource{
		PhysicalID: "cb-9",
		Spec: map[string]any{
			"scopeTier": "org", "connector": "example-erp", "credentialKind": "basic",
			"credentialFields":    map[string]any{"username": "svc-xema"},
			"allowedCapabilities": []any{"connector.call"},
			// A misbehaving server echoing a secret must not reach the model.
			"secretFields": map[string]any{"password": "leak"},
		},
		Status: map[string]any{"version": float64(3)},
	})
	if !m.SecretFields.IsNull() {
		t.Error("read-back must never set secret_fields")
	}
	if m.SecretVersion.ValueString() != "v1" {
		t.Errorf("read-back must not touch secret_version: %v", m.SecretVersion)
	}
	if m.Version.ValueInt64() != 3 || len(m.AllowedCapabilities.Elements()) != 1 {
		t.Errorf("read-back = %+v", m)
	}
	if m.CredentialFields.Elements()["username"].(types.String).ValueString() != "svc-xema" {
		t.Errorf("credential_fields = %v", m.CredentialFields)
	}
}

func connectorBindingServer(t *testing.T) *fakeKindServer {
	t.Helper()
	version := 1
	return newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		switch c.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "credential-binding", "physicalId": "cb-9"})
			return
		case http.MethodPut:
			if _, ok := c.Body["spec"].(map[string]any)["secretFields"]; ok {
				version++
			}
		}
		writeData(w, map[string]any{
			"kind": "credential-binding", "physicalId": "cb-9",
			"spec": map[string]any{
				"scopeTier": "org", "connector": "example-erp", "credentialKind": "basic",
				"credentialFields": map[string]any{"username": "svc-xema"},
			},
			"status": map[string]any{"version": version},
		})
	})
}

func TestConnectorCredentialBindingCreateReadRotate(t *testing.T) {
	ctx := context.Background()
	srv := connectorBindingServer(t)
	r := &connectorCredentialBindingResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	sch := schemaOf(t, r)

	// Create: the secret is sent once and never reaches state.
	plan := connectorBindingModel("v1")
	plan.ID = types.StringUnknown()
	plan.Version = types.Int64Unknown()
	cfg := connectorBindingModel("v1")
	cfg.SecretFields = secretMap("fake-secret")
	createResp := resource.CreateResponse{State: stateFrom(t, sch, connectorBindingModel("v1"))}
	r.Create(ctx, resource.CreateRequest{
		Config: tfsdk.Config{Schema: sch, Raw: stateFrom(t, sch, cfg).Raw},
		Plan:   tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw},
	}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var created connectorCredentialBindingModel
	createResp.State.Get(ctx, &created)
	if created.ID.ValueString() != "cb-9" || !created.SecretFields.IsNull() {
		t.Fatalf("created = %+v", created)
	}
	posts := srv.called(http.MethodPost)
	if len(posts) != 1 || posts[0].Path != "/control-plane/resources/credential-binding" {
		t.Fatalf("posts = %+v", posts)
	}
	spec, _ := posts[0].Body["spec"].(map[string]any)
	if f, _ := spec["secretFields"].(map[string]any); f["password"] != "fake-secret" || spec["bindingKind"] != "connection" {
		t.Errorf("create spec = %v", spec)
	}

	// Read keeps the same id and shows no secret.
	readResp := resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, &readResp)
	if readResp.Diagnostics.HasError() || readResp.State.Raw.IsNull() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}

	// Update with an unchanged secret_version sends no secretFields; a changed one rotates in place.
	update := func(version string) connectorCredentialBindingModel {
		t.Helper()
		ucfg := connectorBindingModel(version)
		ucfg.SecretFields = secretMap("fake-secret-2")
		resp := resource.UpdateResponse{State: createResp.State}
		r.Update(ctx, resource.UpdateRequest{
			Config: tfsdk.Config{Schema: sch, Raw: stateFrom(t, sch, ucfg).Raw},
			Plan:   tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, connectorBindingModel(version)).Raw},
			State:  createResp.State,
		}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("update: %v", resp.Diagnostics)
		}
		var got connectorCredentialBindingModel
		resp.State.Get(ctx, &got)
		if !got.SecretFields.IsNull() || got.ID.ValueString() != "cb-9" {
			t.Errorf("after update: %+v", got)
		}
		return got
	}
	update("v1")
	rotated := update("v2")
	puts := srv.called(http.MethodPut)
	if len(puts) != 2 {
		t.Fatalf("updates = %d, want 2", len(puts))
	}
	spec0, _ := puts[0].Body["spec"].(map[string]any)
	spec1, _ := puts[1].Body["spec"].(map[string]any)
	if _, ok := spec0["secretFields"]; ok {
		t.Error("an unchanged secret_version must not send the secret")
	}
	if f, _ := spec1["secretFields"].(map[string]any); f["password"] != "fake-secret-2" {
		t.Error("a changed secret_version must send the secret")
	}
	if rotated.Version.ValueInt64() != 2 {
		t.Errorf("version after rotation = %d, want 2", rotated.Version.ValueInt64())
	}
}

// A changed secret_version with no secret refuses: it would record a rotation
// that never happened, leaving the old secret live.
func TestConnectorCredentialBindingRotateWithoutSecretRefuses(t *testing.T) {
	ctx := context.Background()
	for name, fields := range map[string]types.Map{
		"null":  types.MapNull(types.StringType),
		"empty": types.MapValueMust(types.StringType, map[string]attr.Value{}),
	} {
		t.Run(name, func(t *testing.T) {
			srv := connectorBindingServer(t)
			r := &connectorCredentialBindingResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
			sch := schemaOf(t, r)
			state := stateFrom(t, sch, connectorBindingModel("v1"))
			cfg := connectorBindingModel("v2")
			cfg.SecretFields = fields
			resp := resource.UpdateResponse{State: state}
			r.Update(ctx, resource.UpdateRequest{
				Config: tfsdk.Config{Schema: sch, Raw: stateFrom(t, sch, cfg).Raw},
				Plan:   tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, connectorBindingModel("v2")).Raw},
				State:  state,
			}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("a rotation without secret_fields must refuse")
			}
			if puts := srv.called(http.MethodPut); len(puts) != 0 {
				t.Errorf("updates = %d, want 0", len(puts))
			}
			var got connectorCredentialBindingModel
			resp.State.Get(ctx, &got)
			if got.SecretVersion.ValueString() != "v1" {
				t.Errorf("secret_version = %q, want v1", got.SecretVersion.ValueString())
			}
		})
	}
}

func TestConnectorCredentialBindingReadRemovesGoneAndRevoked(t *testing.T) {
	ctx := context.Background()
	gone := true
	srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		if gone {
			writeAPIError(w, http.StatusNotFound, "RESOURCE_NOT_FOUND", "gone")
			return
		}
		writeData(w, map[string]any{"kind": "credential-binding", "physicalId": "cb-9",
			"spec": map[string]any{"scopeTier": "org"}, "status": map[string]any{"state": "revoked"}})
	})
	r := &connectorCredentialBindingResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	sch := schemaOf(t, r)
	for _, isGone := range []bool{true, false} {
		gone = isGone
		st := stateFrom(t, sch, connectorBindingModel("v1"))
		resp := resource.ReadResponse{State: st}
		r.Read(ctx, resource.ReadRequest{State: st}, &resp)
		if resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
			t.Errorf("gone=%v must leave state: %v", isGone, resp.Diagnostics)
		}
	}
}

func TestConnectorCredentialBindingRefusalSurfacesTheServerBody(t *testing.T) {
	ctx := context.Background()
	srv := newFakeKindServer(t, func(c seenCall, w http.ResponseWriter) {
		writeAPIError(w, http.StatusUnprocessableEntity, "RESOURCE_SPEC_INVALID", "credential kind \"oauth\" is not declared by example-erp; declared: basic")
	})
	r := &connectorCredentialBindingResource{client: client.New(srv.URL, "org-1", "tok", srv.Client())}
	sch := schemaOf(t, r)
	plan := connectorBindingModel("v1")
	resp := resource.CreateResponse{State: stateFrom(t, sch, plan)}
	r.Create(ctx, resource.CreateRequest{
		Config: tfsdk.Config{Schema: sch, Raw: stateFrom(t, sch, plan).Raw},
		Plan:   tfsdk.Plan{Schema: sch, Raw: stateFrom(t, sch, plan).Raw},
	}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), "declared: basic") {
		t.Fatalf("a 422 must surface its message: %v", resp.Diagnostics)
	}
}
