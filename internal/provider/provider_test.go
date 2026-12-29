// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

func TestProviderMetadata(t *testing.T) {
	p := New("test")()
	var resp provider.MetadataResponse
	p.Metadata(context.Background(), provider.MetadataRequest{}, &resp)

	if resp.TypeName != "xema" {
		t.Fatalf("expected provider type name %q, got %q", "xema", resp.TypeName)
	}
	if resp.Version != "test" {
		t.Fatalf("expected version %q, got %q", "test", resp.Version)
	}
}

func TestProviderSchemaAttributes(t *testing.T) {
	p := New("test")()
	var resp provider.SchemaResponse
	p.Schema(context.Background(), provider.SchemaRequest{}, &resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema diagnostics: %v", resp.Diagnostics)
	}
	// The set is exact, not a minimum. The provider binds to the control plane
	// (`endpoint`) and, for the resources that live on other services, to the one
	// gateway (`api_base_url`) with the same token; any attribute beyond these is
	// another plane the provider would have to authenticate against and answer for.
	want := map[string]bool{"endpoint": true, "org": true, "token": true, "api_base_url": true,
		"service_principal_id": true, "realm": true, "oidc_audience": true,
		"client_id": true, "client_secret": true, "token_endpoint": true,
		"refresh_token": true, "refresh_client_id": true, "refresh_token_endpoint": true}
	for attr := range want {
		if _, ok := resp.Schema.Attributes[attr]; !ok {
			t.Errorf("provider schema missing attribute %q", attr)
		}
	}
	for attr := range resp.Schema.Attributes {
		if !want[attr] {
			t.Errorf("provider schema carries unexpected attribute %q", attr)
		}
	}
}

func TestProviderRegistersResourcesAndDataSources(t *testing.T) {
	xp, ok := New("test")().(*xemaProvider)
	if !ok {
		t.Fatal("New did not return *xemaProvider")
	}

	resources := xp.Resources(context.Background())
	if got := len(resources); got != 36 {
		t.Fatalf("expected 36 resources, got %d", got)
	}

	wantResources := map[string]bool{
		"xema_project":                      false,
		"xema_provider":                     false,
		"xema_model_resolution_rule":        false,
		"xema_model_strategy":               false,
		"xema_org_model_default":            false,
		"xema_directory_binding":            false,
		"xema_public_exposure":              false,
		"xema_role":                         false,
		"xema_authorization_binding":        false,
		"xema_authorization_relationship":   false,
		"xema_guardrail":                    false,
		"xema_org":                          false,
		"xema_deliverable_spec":             false,
		"xema_biome_install":                false,
		"xema_portal":                       false,
		"xema_agent":                        false,
		"xema_service_principal":            false,
		"xema_team":                         false,
		"xema_environment":                  false,
		"xema_skill":                        false,
		"xema_model":                        false,
		"xema_space":                        false,
		"xema_org_setting":                  false,
		"xema_credential_binding":           false,
		"xema_credential_default":           false,
		"xema_egress_destinations":          false,
		"xema_connection":                   false,
		"xema_connector_credential_binding": false,
		"xema_service_consent":              false,
		"xema_installation_binding":         false,
		"xema_federated_credential":         false,
	}
	for _, factory := range resources {
		var resp resource.MetadataResponse
		factory().Metadata(
			context.Background(),
			resource.MetadataRequest{ProviderTypeName: "xema"},
			&resp,
		)
		if _, ok := wantResources[resp.TypeName]; ok {
			wantResources[resp.TypeName] = true
		}
	}
	for name, seen := range wantResources {
		if !seen {
			t.Errorf("resource %q not registered", name)
		}
	}
}

// TestResourceSchemasValid instantiates every registered resource and exercises
// its Schema, asserting the framework reports no diagnostics — this catches a
// malformed attribute (bad nesting, missing element type, etc.) at unit time.
func TestResourceSchemasValid(t *testing.T) {
	xp, ok := New("test")().(*xemaProvider)
	if !ok {
		t.Fatal("New did not return *xemaProvider")
	}
	for _, factory := range xp.Resources(context.Background()) {
		var meta resource.MetadataResponse
		factory().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "xema"}, &meta)
		var resp resource.SchemaResponse
		factory().Schema(context.Background(), resource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("resource %q schema diagnostics: %v", meta.TypeName, resp.Diagnostics)
		}
	}

	if got := len(xp.DataSources(context.Background())); got != 30 {
		t.Fatalf("expected 30 data sources, got %d", got)
	}
}

// gatewayResources are the resources that are not control-plane kinds: they call
// their own service through the gateway (`api_base_url`), so they have no
// control-plane kind a data source could read. A federated credential is a
// sub-resource of a service principal, with no kind of its own. A new entry needs that reason.
var gatewayResources = map[string]bool{
	"xema_service_consent":        true,
	"xema_installation_binding":   true,
	"xema_federated_credential":   true,
	"xema_runner_enrollment":      true,
	"xema_org_runtime_image":      true,
	"xema_org_runtime_boot_image": true,
	"xema_process_org_image":      true,
}

// buildInputDataSources read something built outside Terraform that a resource
// takes as input. A new entry needs that reason; none reads a preview of a lock.
var buildInputDataSources = map[string]bool{
	"xema_workspace_image_variant": true,
}

// TestEveryDataSourceReadsAManagedKind pins the data sources to the resource
// kinds, one for one: a data source is the read-by-id view of a kind the
// control plane manages, and nothing else.
//
// Only the sealed lock `xema edition seal` produces is a lock; no deployment
// admits an unsealed preview. A data source that names a preview a lock hands
// Terraform a value that looks admissible wherever a lock is required, so the
// provider publishes neither. A new data source without a resource of the same
// name fails here.
func TestEveryDataSourceReadsAManagedKind(t *testing.T) {
	xp, ok := New("test")().(*xemaProvider)
	if !ok {
		t.Fatal("New did not return *xemaProvider")
	}

	kinds := map[string]bool{}
	for _, factory := range xp.Resources(context.Background()) {
		var meta resource.MetadataResponse
		factory().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "xema"}, &meta)
		kinds[meta.TypeName] = false
	}
	for _, factory := range xp.DataSources(context.Background()) {
		var meta datasource.MetadataResponse
		factory().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "xema"}, &meta)
		if buildInputDataSources[meta.TypeName] {
			continue
		}
		if _, ok := kinds[meta.TypeName]; !ok {
			t.Errorf("data source %q reads no managed resource kind", meta.TypeName)
			continue
		}
		kinds[meta.TypeName] = true
	}
	for name, seen := range kinds {
		if gatewayResources[name] {
			continue
		}
		if !seen {
			t.Errorf("resource %q has no matching data source", name)
		}
	}
}

// TestDataSourceSchemasValid instantiates every registered data source and
// exercises its Schema, asserting the framework reports no diagnostics.
func TestDataSourceSchemasValid(t *testing.T) {
	xp, ok := New("test")().(*xemaProvider)
	if !ok {
		t.Fatal("New did not return *xemaProvider")
	}
	for _, factory := range xp.DataSources(context.Background()) {
		var meta datasource.MetadataResponse
		factory().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "xema"}, &meta)
		var resp datasource.SchemaResponse
		factory().Schema(context.Background(), datasource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("data source %q schema diagnostics: %v", meta.TypeName, resp.Diagnostics)
		}
	}
}
