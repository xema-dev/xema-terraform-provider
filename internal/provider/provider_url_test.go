// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestConfigureWarnsAboutAnUnencryptedURL(t *testing.T) {
	for url, warnings := range map[string]int{
		"http://api.example.test":  1,
		"https://api.example.test": 0,
		"http://127.0.0.1:8080":    0,
		"ftp://api.example.test":   0,
		"api.example.test":         0,
		"http://%zz":               0,
	} {
		t.Setenv(envAPIBaseURL, "")
		resp := configureProvider(t, url, noOrg)
		if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != warnings {
			t.Errorf("endpoint %s: %v", url, resp.Diagnostics)
		}
		t.Setenv(envAPIBaseURL, url)
		resp = configureProvider(t, "https://api.example.test", noOrg)
		if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != warnings {
			t.Errorf("api_base_url %s: %v", url, resp.Diagnostics)
		}
	}
}

func TestConfigureDoesNotWarnBesideTheFederatedRefusal(t *testing.T) {
	for _, name := range []string{
		envEndpoint, envOrg, envToken, envClientID, envClientSecret, envTokenEndpoint,
		envRefreshToken, envRefreshClientID, envRefreshTokenEndpoint,
	} {
		t.Setenv(name, "")
	}
	t.Setenv(envServicePrincipalID, "sp")
	t.Setenv(envRealm, "realm")
	t.Setenv(envOIDCAudience, "aud")
	t.Setenv(envAPIBaseURL, "http://api.example.test")
	ctx := context.Background()
	p := New("test")()
	var sch provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sch)
	resp := &provider.ConfigureResponse{}
	p.Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config{
		Schema: sch.Schema,
		Raw: providerConfigValue(ctx, sch.Schema, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://api.example.test"),
		}),
	}}, resp)
	if !resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 0 {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
}
