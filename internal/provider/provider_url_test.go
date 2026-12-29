// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import "testing"

func TestConfigureRefusesAnUnencryptedURL(t *testing.T) {
	for url, wantError := range map[string]bool{
		"http://api.example.test":  true,
		"https://api.example.test": false,
		"http://127.0.0.1:8080":    false,
	} {
		t.Setenv(envAPIBaseURL, "")
		resp := configureProvider(t, url, noOrg)
		if resp.Diagnostics.HasError() != wantError {
			t.Errorf("endpoint %s: %v", url, resp.Diagnostics)
		}
		t.Setenv(envAPIBaseURL, url)
		resp = configureProvider(t, "https://api.example.test", noOrg)
		if resp.Diagnostics.HasError() != wantError {
			t.Errorf("api_base_url %s: %v", url, resp.Diagnostics)
		}
	}
}
