// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// notServerFilled names the optional attributes the server never answers with a
// value of its own, each with the reason. Everything else optional is also
// computed, because a create or update reads the resource back: an attribute the
// configuration leaves null that the server then fills is otherwise refused by
// Terraform as an inconsistent result after apply.
var notServerFilled = map[string]string{
	"xema_provider.api_key":                                  "write-only secret: the API never returns it",
	"xema_biome_install.accept_permissions":                  "operator intent sent with the install: the server never reports it, so the read-back keeps the configured value",
	"xema_authorization_binding.definition_id":               "the author's role target: the server stores what it is given, else nothing",
	"xema_authorization_binding.capability":                  "the author's capability target: the server stores what it is given, else nothing",
	"xema_authorization_binding.role_name":                   "the author's named role target: the server stores the name it is given, else nothing",
	"xema_authorization_binding.environment_ref":             "the author's environment: the server stores what it is given, else nothing",
	"xema_authorization_binding.until":                       "the author's end time: the server stores what it is given, else nothing",
	"xema_authorization_binding.where":                       "the author's condition: the door's rewrite is kept in where_normalized, so the declared form is kept",
	"xema_authorization_binding.except":                      "the author's narrowing: the server stores what it is given, else nothing",
	"xema_guardrail.parameters":                              "the author's parameters: the server stores what it is given, else nothing; the declared form is kept while the server's is the same JSON",
	"xema_guardrail.until":                                   "the author's end time: the server stores what it is given, else nothing",
	"xema_role_assignment.environment_ref":                   "the author's environment: the server stores what it is given, else nothing",
	"xema_role_assignment.until":                             "the author's end time: the server stores what it is given, else nothing",
	"xema_service_principal.description":                     "the author's text: the server stores what it is given, else nothing",
	"xema_federated_credential.description":                  "the author's text: the server stores what it is given, else nothing",
	"xema_service_principal.rotation_trigger":                "a provider-side trigger the server never sees",
	"xema_credential_binding.secret_version":                 "a provider-side rotation label the server never sees",
	"xema_credential_binding.project_id":                     "the author's project: the server stores what it is given, else nothing",
	"xema_credential_binding.header_name":                    "the author's header: the server stores what it is given, else nothing",
	"xema_connector_credential_binding.secret_version":       "a provider-side rotation label the server never sees",
	"xema_connector_credential_binding.secret_fields":        "write-only: the server never returns it",
	"xema_connector_credential_binding.credential_fields":    "the author's fields: the server stores what it is given, else nothing",
	"xema_connector_credential_binding.allowed_actions":      "the author's actions: the server stores what it is given, else nothing",
	"xema_connector_credential_binding.allowed_resources":    "the author's resources: the server stores what it is given, else nothing",
	"xema_connector_credential_binding.allowed_capabilities": "the author's capabilities: the server stores what it is given, else nothing",
	"xema_credential_default.project_id":                     "the author's project: the server stores what it is given, else nothing",
	"xema_egress_destinations.grants":                        "the author's grants: the server stores what it is given, else nothing",
	"xema_standing_grant.where":                              "the author's scope: the API's admitted form is kept in where_normalized, so the declared form is kept",
	"xema_standing_grant.credential_binding_id":              "the author's pointer: the API stores what it is given, else nothing",
	"xema_installation_binding.until":                        "the author's end time: the door stores what it is given, else nothing",
	"xema_portal.subdomain":                                  "retired: the control plane refuses a declaration carrying it",
	"xema_model_resolution_rule.target_temperature":          "the rule's author sets it: the server stores what it is given, else null, and fills no default",
	"xema_model_resolution_rule.target_reasoning_effort":     "the rule's author sets it: the server stores what it is given, else null, and fills no default",
}

func resourceSchemas(t *testing.T) map[string]schema.Schema {
	t.Helper()
	ctx := context.Background()
	out := map[string]schema.Schema{}
	for _, factory := range (&xemaProvider{}).Resources(ctx) {
		r := factory()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "xema"}, &meta)
		var sch resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &sch)
		out[meta.TypeName] = sch.Schema
	}
	return out
}

func TestOptionalAttributesAcceptTheServersValue(t *testing.T) {
	for typeName, sch := range resourceSchemas(t) {
		for name, attr := range sch.Attributes {
			if !attr.IsOptional() || attr.IsComputed() {
				continue
			}
			if _, ok := notServerFilled[typeName+"."+name]; !ok {
				t.Errorf("%s.%s is optional and not computed, so a value the server fills fails the apply", typeName, name)
			}
		}
	}
}

func TestIdentityAttributesPlanAReplacement(t *testing.T) {
	identity := map[string][]string{
		"xema_biome_install":              {"biome_id"},
		"xema_team":                       {"slug"},
		"xema_environment":                {"slug", "kind"},
		"xema_role":                       {"slug"},
		"xema_role_assignment":            {"definition_id", "scope_ref", "environment_ref", "until"},
		"xema_authorization_binding":      {"target_kind", "definition_id", "capability", "role_name", "scope_ref", "environment_ref", "until"},
		"xema_authorization_relationship": {"expires_at"},
		"xema_guardrail":                  {"scope_ref", "effect"},
		"xema_skill":                      {"slug", "scope", "kind", "parent_slug"},
		"xema_portal":                     {"slug"},
		"xema_service_principal":          {"name", "display_name"},
		"xema_model":                      {"provider_id", "model_id"},
		"xema_org_setting":                {"key"},
		"xema_credential_binding":         {"scope_tier", "project_id", "auth_type"},
		"xema_credential_default":         {"scope_tier", "project_id"},
		"xema_standing_grant":             {"subject_kind", "subject_ref", "capability", "environment", "credential_binding_id"},
		"xema_service_consent":            {"principal"},
		"xema_installation_binding":       {"role", "subject", "until"},
		"xema_project":                    {"managed_key"},
	}
	schemas := resourceSchemas(t)
	for typeName, names := range identity {
		for _, name := range names {
			attr, ok := schemas[typeName].Attributes[name].(schema.StringAttribute)
			if !ok {
				t.Errorf("%s.%s is not a string attribute", typeName, name)
				continue
			}
			if len(attr.PlanModifiers) == 0 {
				t.Errorf("%s.%s can change only by replacing the resource, and plans no replacement", typeName, name)
			}
		}
	}
}

func TestEnvironmentLeftUnsetTakesTheServersDefaults(t *testing.T) {
	ctx := context.Background()
	m := environmentModel{
		Slug:                types.StringValue("staging"),
		Kind:                types.StringValue("project"),
		Description:         types.StringUnknown(),
		AllowedCapabilities: types.ListUnknown(types.StringType),
		ApprovalRules:       jsontypes.NewNormalizedUnknown(),
		RuntimeLimits:       jsontypes.NewNormalizedUnknown(),
	}
	spec, err := m.toSpec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"slug": "staging", "kind": "project"}; !reflect.DeepEqual(spec, want) {
		t.Fatalf("spec = %v, want %v", spec, want)
	}
	if err := m.applyReadback(ctx, map[string]any{
		"slug":          "staging",
		"kind":          "project",
		"approvalRules": []any{},
		"runtimeLimits": map[string]any{},
	}); err != nil {
		t.Fatal(err)
	}
	if m.RuntimeLimits.ValueString() != "{}" || m.ApprovalRules.ValueString() != "[]" {
		t.Fatalf("runtime_limits = %s, approval_rules = %s", m.RuntimeLimits, m.ApprovalRules)
	}
	if m.Description.IsUnknown() || m.AllowedCapabilities.IsUnknown() {
		t.Fatal("an attribute stayed unknown after the read-back")
	}
}

func TestModelLeftUnsetTakesTheServersCapabilities(t *testing.T) {
	ctx := context.Background()
	m := modelModel{
		ProviderID:    types.StringValue("p"),
		ModelID:       types.StringValue("m"),
		DisplayName:   types.StringValue("M"),
		ContextWindow: types.Int64Value(1),
		Capabilities:  types.ListUnknown(types.StringType),
		Modalities:    types.ListUnknown(types.StringType),
		IsActive:      types.BoolUnknown(),
	}
	spec, err := m.toSpec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, sent := spec["capabilities"]; sent {
		t.Fatal("an unset capabilities was sent")
	}
	if err := m.applyReadback(ctx, map[string]any{
		"providerId":   "p",
		"modelId":      "m",
		"displayName":  "M",
		"capabilities": []any{"chat"},
		"modalities":   []any{},
		"isActive":     true,
	}); err != nil {
		t.Fatal(err)
	}
	if !m.Capabilities.Equal(strList("chat")) {
		t.Fatalf("capabilities = %s", m.Capabilities)
	}
	if !m.Modalities.IsNull() {
		t.Fatalf("modalities = %s, want null", m.Modalities)
	}
}
