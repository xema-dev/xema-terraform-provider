// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import "testing"

func TestConfigureWarnsAboutAnUnencryptedURL(t *testing.T) {
	for url, warnings := range map[string]int{
		"http://api.example.test":  1,
		"https://api.example.test": 0,
		"http://127.0.0.1:8080":    0,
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
