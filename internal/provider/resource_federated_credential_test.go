// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	fwvalidator "github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

const (
	testGitHubIssuer  = "https://token.actions.githubusercontent.com"
	testGitHubSubject = "repo:acme/billing:environment:prod"
	testAudience      = "https://realm.example/federation/deploy"
)

// federatedServer answers as the control plane does for a federated principal
// and its federated credentials.
type federatedServer struct {
	*httptest.Server
	principalSpec map[string]any
	credentials   map[string]map[string]any
	sentKeys      []string
	sentBody      map[string]any
	// refuse, when set, answers a credential create with 422 and this code.
	refuse string
	// withdrawn counts DELETEs of a credential.
	withdrawn int
}

func fakeFederatedControlPlane(t *testing.T) *federatedServer {
	t.Helper()
	const base = "/control-plane/resources/service-principal"
	fake := &federatedServer{credentials: map[string]map[string]any{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, base)
		switch {
		case r.Method == http.MethodPost && rest == "":
			var body struct {
				Spec map[string]any `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fake.principalSpec = body.Spec
			w.WriteHeader(http.StatusCreated)
			writeData(w, map[string]any{"kind": "service-principal", "physicalId": "sp-f", "managedKey": body.Spec["name"]})
		case r.Method == http.MethodGet && rest == "/sp-f":
			writeData(w, map[string]any{
				"kind": "service-principal", "physicalId": "sp-f", "managedKey": "deploy",
				"spec": fake.principalSpec, "status": map[string]any{"state": "ACTIVE"},
			})
		case r.Method == http.MethodPost && rest == "/sp-f/federated-credentials":
			if fake.refuse != "" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": fake.refuse, "message": "the subject must be exact"})
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			fake.sentBody = body
			fake.sentKeys = append(fake.sentKeys, r.Header.Get("Idempotency-Key"))
			cred := map[string]any{
				"id": "fc-1", "principalId": "sp-f", "issuer": body["issuer"], "subject": body["subject"],
				"audience": body["audience"], "claims": body["claims"], "description": body["description"], "createdAt": "2026-12-04T10:00:00.000Z",
			}
			fake.credentials["fc-1"] = cred
			w.WriteHeader(http.StatusCreated)
			writeData(w, cred)
		case r.Method == http.MethodGet && strings.HasPrefix(rest, "/sp-f/federated-credentials/"):
			cred := fake.credentials[strings.TrimPrefix(rest, "/sp-f/federated-credentials/")]
			if cred == nil {
				http.NotFound(w, r)
				return
			}
			writeData(w, cred)
		case r.Method == http.MethodDelete && strings.HasPrefix(rest, "/sp-f/federated-credentials/"):
			fake.withdrawn++
			id := strings.TrimPrefix(rest, "/sp-f/federated-credentials/")
			if fake.credentials[id] == nil {
				http.NotFound(w, r)
				return
			}
			delete(fake.credentials, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func fcSchema(t *testing.T, r *federatedCredentialResource) (schema.Schema, tftypes.Object) {
	t.Helper()
	ctx := context.Background()
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	return sr.Schema, sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
}

func fcValue(obj tftypes.Object, set map[string]tftypes.Value) tftypes.Value {
	vals := map[string]tftypes.Value{}
	for name, typ := range obj.AttributeTypes {
		vals[name] = tftypes.NewValue(typ, nil)
	}
	for k, v := range set {
		vals[k] = v
	}
	return tftypes.NewValue(obj, vals)
}

func newFederatedCredentialResource(fake *federatedServer) *federatedCredentialResource {
	return &federatedCredentialResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
}

func createFederatedCredential(t *testing.T, fake *federatedServer) (*federatedCredentialResource, tfsdk.State, resource.CreateResponse) {
	t.Helper()
	r := newFederatedCredentialResource(fake)
	sch, obj := fcSchema(t, r)
	plan := fcValue(obj, map[string]tftypes.Value{
		"id":                   tfUnknown(),
		"service_principal_id": tfStr("sp-f"),
		"issuer":               tfStr(testGitHubIssuer),
		"subject":              tfStr(testGitHubSubject),
		"description":          tfStr("prod deploy"),
		"audience":             tfStr(testAudience),
		"claims": tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{
			"repository_id": tfStr("123"), "repository_owner_id": tfStr("456"),
		}),
		"created_at": tfUnknown(),
	})
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: plan}}, &resp)
	return r, resp.State, resp
}

func readFC(t *testing.T, state tfsdk.State) federatedCredentialModel {
	t.Helper()
	var got federatedCredentialModel
	if diags := state.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	return got
}

func TestFederatedCredentialCreateThenReadIsStable(t *testing.T) {
	fake := fakeFederatedControlPlane(t)
	r, state, resp := createFederatedCredential(t, fake)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	created := readFC(t, state)
	if created.ID.ValueString() != "fc-1" || created.Audience.ValueString() != testAudience || len(created.Claims.Elements()) != 2 ||
		created.Subject.ValueString() != testGitHubSubject || created.Description.ValueString() != "prod deploy" {
		t.Fatalf("state = %+v", created)
	}
	if len(fake.sentKeys) != 1 || fake.sentKeys[0] == "" {
		t.Fatalf("create must send an Idempotency-Key, sent %v", fake.sentKeys)
	}

	// A refresh finds the same credential, so the next plan has no change.
	readResp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	if again := readFC(t, readResp.State); !again.Claims.Equal(created.Claims) || again.Audience != created.Audience || again.ID != created.ID {
		t.Fatalf("refresh changed state: %+v vs %+v", again, created)
	}
	if fake.sentBody["audience"] != testAudience || fake.sentBody["claims"] == nil {
		t.Fatalf("create must send audience and claims, sent %v", fake.sentBody)
	}
}

func TestFederatedCredentialDestroyWithdraws(t *testing.T) {
	fake := fakeFederatedControlPlane(t)
	r, state, _ := createFederatedCredential(t, fake)
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() || fake.withdrawn != 1 || len(fake.credentials) != 0 {
		t.Fatalf("withdrawn=%d held=%d diags=%v", fake.withdrawn, len(fake.credentials), resp.Diagnostics)
	}
	// Withdrawing a credential that is already gone is done.
	again := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &again)
	if again.Diagnostics.HasError() {
		t.Fatalf("a 404 on delete is success: %v", again.Diagnostics)
	}
}

func TestFederatedCredentialWithdrawnOutOfBandPlansARecreate(t *testing.T) {
	fake := fakeFederatedControlPlane(t)
	r, state, _ := createFederatedCredential(t, fake)
	delete(fake.credentials, "fc-1")
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("a 404 must not be an error: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("a withdrawn credential must leave state, so the plan creates it again")
	}
}

func TestFederatedCredentialRefusalNamesTheCode(t *testing.T) {
	fake := fakeFederatedControlPlane(t)
	fake.refuse = "FEDERATED_SUBJECT_NOT_EXACT"
	_, _, resp := createFederatedCredential(t, fake)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a refusal must be a diagnostic")
	}
	got := resp.Diagnostics[0].Summary() + " " + resp.Diagnostics[0].Detail()
	if !strings.Contains(got, "FEDERATED_SUBJECT_NOT_EXACT") || !strings.Contains(got, "must be exact") {
		t.Fatalf("diagnostic must carry the code and the detail, got %q", got)
	}
}

func TestFederatedCredentialClaimsRefusalNamesTheCode(t *testing.T) {
	fake := fakeFederatedControlPlane(t)
	fake.refuse = "FEDERATED_CLAIMS_INSUFFICIENT"
	_, _, resp := createFederatedCredential(t, fake)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a refusal must be a diagnostic")
	}
	if got := resp.Diagnostics[0].Summary() + " " + resp.Diagnostics[0].Detail(); !strings.Contains(got, "FEDERATED_CLAIMS_INSUFFICIENT") {
		t.Fatalf("diagnostic must carry the code, got %q", got)
	}
}

func TestFederatedCredentialClaimsValidator(t *testing.T) {
	claims := func(n int, key, value string) types.Map {
		elems := map[string]attr.Value{}
		for i := 0; i < n; i++ {
			elems[fmt.Sprintf("k%d", i)] = types.StringValue("v")
		}
		if key != "" {
			elems[key] = types.StringValue(value)
		}
		return types.MapValueMust(types.StringType, elems)
	}
	cases := []struct {
		name string
		v    types.Map
		bad  bool
	}{
		{"one claim", claims(1, "", ""), false},
		{"ten claims", claims(10, "", ""), false},
		{"none", claims(0, "", ""), true},
		{"eleven", claims(11, "", ""), true},
		{"wildcard value", claims(0, "tid", "*"), true},
		{"blank value", claims(0, "tid", ""), true},
		{"space in key", claims(0, " tid", "x"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var resp fwvalidator.MapResponse
			exactClaimsValidator{}.ValidateMap(context.Background(), fwvalidator.MapRequest{Path: path.Root("claims"), ConfigValue: c.v}, &resp)
			if resp.Diagnostics.HasError() != c.bad {
				t.Fatalf("refused=%v, want %v: %v", resp.Diagnostics.HasError(), c.bad, resp.Diagnostics)
			}
		})
	}
}

func TestFederatedCredentialPlanRefusesInexactValues(t *testing.T) {
	cases := []struct {
		name  string
		v     exactValueValidator
		value string
		bad   bool
	}{
		{"star subject", exactValueValidator{}, "repo:acme/*", true},
		{"glob question", exactValueValidator{}, "repo:acme/b?lling", true},
		{"brackets", exactValueValidator{}, "repo:acme/[a]", true},
		{"braces", exactValueValidator{}, "repo:{a,b}", true},
		{"empty", exactValueValidator{}, "", true},
		{"leading space", exactValueValidator{}, " repo:acme/x", true},
		{"trailing newline", exactValueValidator{}, "repo:acme/x\n", true},
		{"control character", exactValueValidator{}, "repo:acme/\x00x", true},
		{"http issuer", exactValueValidator{scheme: federatedIssuerScheme}, "http://issuer.example", true},
		{"exact subject", exactValueValidator{}, testGitHubSubject, false},
		{"object id subject", exactValueValidator{}, "0d2f8b6e-1a2b-4c3d-9e8f-001122334455", false},
		{"https issuer", exactValueValidator{scheme: federatedIssuerScheme}, testGitHubIssuer, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var resp fwvalidator.StringResponse
			c.v.ValidateString(context.Background(), fwvalidator.StringRequest{ConfigValue: types.StringValue(c.value)}, &resp)
			if resp.Diagnostics.HasError() != c.bad {
				t.Fatalf("%q: refused=%v, want %v", c.value, resp.Diagnostics.HasError(), c.bad)
			}
		})
	}
}

func TestFederatedCredentialSchemaReplacesOnEveryArgument(t *testing.T) {
	sch, _ := fcSchema(t, &federatedCredentialResource{})
	for _, name := range []string{"service_principal_id", "issuer", "subject", "description", "audience"} {
		attr := sch.Attributes[name].(schema.StringAttribute)
		if len(attr.PlanModifiers) == 0 {
			t.Errorf("%s must replace the credential", name)
		}
	}
	if claims := sch.Attributes["claims"].(schema.MapAttribute); len(claims.PlanModifiers) == 0 || !claims.Required {
		t.Error("claims must be required and replace the credential")
	}
}

func TestFederatedCredentialImportSplitsTheId(t *testing.T) {
	r := &federatedCredentialResource{}
	sch, obj := fcSchema(t, r)
	resp := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "sp-f/fc-1"}, &resp)
	got := readFCPartial(t, resp)
	if got.ServicePrincipalID.ValueString() != "sp-f" || got.ID.ValueString() != "fc-1" {
		t.Fatalf("import = %+v", got)
	}
	for _, bad := range []string{"fc-1", "/fc-1", "sp-f/", "a/b/c"} {
		bresp := resource.ImportStateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
		r.ImportState(context.Background(), resource.ImportStateRequest{ID: bad}, &bresp)
		if !bresp.Diagnostics.HasError() {
			t.Errorf("import id %q must be refused", bad)
		}
	}
}

func readFCPartial(t *testing.T, resp resource.ImportStateResponse) federatedCredentialModel {
	t.Helper()
	return readFC(t, resp.State)
}

// createFederatedPrincipal creates a federated principal against the fake.
func createFederatedPrincipal(t *testing.T, fake *federatedServer) (*servicePrincipalResource, resource.CreateResponse) {
	t.Helper()
	r := &servicePrincipalResource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	sch, obj := servicePrincipalSchema(t, r)
	plan := spValue(obj, map[string]tftypes.Value{
		"id": tfUnknown(), "name": tfStr("deploy"), "display_name": tfStr("Deploy"),
		"authentication": tfStr(authenticationFederated),
		"client_id":      tfUnknown(), "token_endpoint": tfUnknown(), "credential_revision": tfUnknown(),
		"state": tfUnknown(), "client_secret": tfUnknown(), "audience": tfUnknown(),
	})
	resp := resource.CreateResponse{State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(obj, nil)}}
	r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: plan}}, &resp)
	return r, resp
}

func TestFederatedServicePrincipalHoldsNoSecret(t *testing.T) {
	fake := fakeFederatedControlPlane(t)
	r, resp := createFederatedPrincipal(t, fake)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	if fake.principalSpec["authentication"] != "federated" {
		t.Fatalf("create must send authentication: federated, sent %v", fake.principalSpec)
	}
	got := readSP(t, resp.State)
	if got.ID.ValueString() != "sp-f" || got.Authentication.ValueString() != authenticationFederated || got.State.ValueString() != "ACTIVE" {
		t.Fatalf("state = %+v", got)
	}
	for name, v := range map[string]types.String{
		"client_secret": got.ClientSecret, "client_id": got.ClientID, "token_endpoint": got.TokenEndpoint,
		"credential_revision": got.CredentialRevision, "audience": got.Audience,
	} {
		if !v.IsNull() {
			t.Errorf("%s must be null on a federated principal, got %q", name, v.ValueString())
		}
	}
	if !got.RotationOverlapSeconds.IsNull() {
		t.Errorf("rotation_overlap_seconds must be null, got %v", got.RotationOverlapSeconds)
	}

	// A refresh and a re-plan keep it so.
	readResp := resource.ReadResponse{State: resp.State}
	r.Read(context.Background(), resource.ReadRequest{State: resp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	if again := readSP(t, readResp.State); again != got {
		t.Fatalf("refresh changed state: %+v vs %+v", again, got)
	}
	sch, obj := servicePrincipalSchema(t, r)
	plan := tfsdk.Plan{Schema: sch, Raw: spValue(obj, map[string]tftypes.Value{
		"id": tfStr("sp-f"), "name": tfStr("deploy"), "display_name": tfStr("Deploy"),
		"authentication": tfStr(authenticationFederated), "state": tfStr("ACTIVE"),
		"client_id": tfUnknown(), "client_secret": tfUnknown(), "token_endpoint": tfUnknown(),
		"credential_revision": tfUnknown(), "audience": tfUnknown(),
		"rotation_overlap_seconds": tftypes.NewValue(tftypes.Number, 300),
	})}
	mp := resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{Config: tfsdk.Config{Schema: sch, Raw: plan.Raw}, Plan: plan, State: resp.State}, &mp)
	if mp.Diagnostics.HasError() {
		t.Fatalf("modify plan: %v", mp.Diagnostics)
	}
	var planned servicePrincipalModel
	mp.Plan.Get(context.Background(), &planned)
	if planned != got {
		t.Fatalf("re-plan differs from state: %+v vs %+v", planned, got)
	}
}

func TestFederatedServicePrincipalRefusesRotationSettings(t *testing.T) {
	r := &servicePrincipalResource{}
	sch, obj := servicePrincipalSchema(t, r)
	validate := func(set map[string]tftypes.Value) resource.ValidateConfigResponse {
		var resp resource.ValidateConfigResponse
		cfg := tfsdk.Config{Schema: sch, Raw: spValue(obj, set)}
		r.ConfigValidators(context.Background())[0].ValidateResource(context.Background(), resource.ValidateConfigRequest{Config: cfg}, &resp)
		return resp
	}
	fed := tfStr(authenticationFederated)
	if resp := validate(map[string]tftypes.Value{"authentication": fed}); resp.Diagnostics.HasError() {
		t.Fatalf("a bare federated principal is valid: %v", resp.Diagnostics)
	}
	if resp := validate(map[string]tftypes.Value{"authentication": fed, "rotation_trigger": tfStr("1")}); !resp.Diagnostics.HasError() {
		t.Fatal("rotation_trigger must be refused on a federated principal")
	}
	if resp := validate(map[string]tftypes.Value{"authentication": fed, "rotation_overlap_seconds": tftypes.NewValue(tftypes.Number, 60)}); !resp.Diagnostics.HasError() {
		t.Fatal("rotation_overlap_seconds must be refused on a federated principal")
	}
	if resp := validate(map[string]tftypes.Value{"rotation_trigger": tfStr("1")}); resp.Diagnostics.HasError() {
		t.Fatalf("a client_secret principal may rotate: %v", resp.Diagnostics)
	}
}

func TestServicePrincipalWithoutAuthenticationPlansEmptyAgainstClientSecret(t *testing.T) {
	sch, _ := servicePrincipalSchema(t, &servicePrincipalResource{})
	attr := sch.Attributes["authentication"].(schema.StringAttribute)
	if attr.Default == nil || len(attr.PlanModifiers) == 0 {
		t.Fatal("authentication must default to client_secret and replace on change")
	}
	// An actual that states no mode, or states client_secret, reads as client_secret.
	for _, spec := range []map[string]any{{"name": "ci", "displayName": "CI"}, {"name": "ci", "displayName": "CI", "authentication": "client_secret"}} {
		var m servicePrincipalModel
		m.applyReadback(&client.Resource{Spec: spec})
		if m.Authentication.ValueString() != authenticationClientSecret {
			t.Fatalf("spec %v read as %q", spec, m.Authentication.ValueString())
		}
	}
	// The existing configuration (no authentication, so the default) against that state plans no change.
	fake := fakeServicePrincipalControlPlane(t)
	r, created := createServicePrincipal(t, fake, "")
	prior := readSP(t, created.State)
	if prior.Authentication.ValueString() != authenticationClientSecret {
		t.Fatalf("authentication = %q", prior.Authentication.ValueString())
	}
	planned := planModify(t, r, created.State, "")
	if planned.Authentication.ValueString() != "" && planned.Authentication != prior.Authentication {
		t.Fatalf("plan authentication %q vs state %q", planned.Authentication.ValueString(), prior.Authentication.ValueString())
	}
	if planned.ClientSecret != prior.ClientSecret || planned.ClientID != prior.ClientID {
		t.Fatal("the credential must stay as in state")
	}
}

func TestAuthenticationReplacesOnlyWhenAKnownPriorModeChanges(t *testing.T) {
	cases := []struct {
		name        string
		state, plan types.String
		replace     bool
	}{
		{"null prior, client_secret plan", types.StringNull(), types.StringValue("client_secret"), false},
		{"null prior, federated plan", types.StringNull(), types.StringValue("federated"), false},
		{"unknown prior", types.StringUnknown(), types.StringValue("federated"), false},
		{"same mode", types.StringValue("client_secret"), types.StringValue("client_secret"), false},
		{"client_secret to federated", types.StringValue("client_secret"), types.StringValue("federated"), true},
		{"federated to client_secret", types.StringValue("federated"), types.StringValue("client_secret"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var resp stringplanmodifier.RequiresReplaceIfFuncResponse
			replaceOnAuthenticationChange(context.Background(), planmodifier.StringRequest{StateValue: c.state, PlanValue: c.plan}, &resp)
			if resp.RequiresReplace != c.replace {
				t.Fatalf("replace = %v, want %v", resp.RequiresReplace, c.replace)
			}
		})
	}
}

func TestServicePrincipalDataSourceReportsAFederatedPrincipal(t *testing.T) {
	fake := fakeFederatedControlPlane(t)
	_, created := createFederatedPrincipal(t, fake)
	if created.Diagnostics.HasError() {
		t.Fatalf("create: %v", created.Diagnostics)
	}
	d := &servicePrincipalDataSource{client: client.New(fake.URL, "org-1", "tok", fake.Client())}
	var sr datasource.SchemaResponse
	d.Schema(context.Background(), datasource.SchemaRequest{}, &sr)
	obj := sr.Schema.Type().TerraformType(context.Background()).(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for name, typ := range obj.AttributeTypes {
		vals[name] = tftypes.NewValue(typ, nil)
	}
	vals["id"] = tfStr("sp-f")
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(obj, nil)}}
	d.Read(context.Background(), datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(obj, vals)}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var got servicePrincipalDataModel
	resp.State.Get(context.Background(), &got)
	if got.Authentication.ValueString() != authenticationFederated || !got.ClientID.IsNull() || !got.TokenEndpoint.IsNull() || !got.CredentialRevision.IsNull() {
		t.Fatalf("data = %+v", got)
	}
}
