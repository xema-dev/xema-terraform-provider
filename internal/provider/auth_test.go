// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"strings"
	"testing"
)

func TestSelectAuthMode(t *testing.T) {
	cc := authInputs{clientID: "cid", clientSecret: "sec", tokenEndpoint: "https://t/token"}
	fed := authInputs{servicePrincipalID: "sp-1", realm: "aura", oidcAudience: "xema-federation"}

	tests := []struct {
		name    string
		in      authInputs
		want    authMode
		wantErr []string
	}{
		{name: "static token", in: authInputs{token: "tok"}, want: authModeStaticToken},
		{name: "client_credentials", in: cc, want: authModeClientCredentials},
		{name: "federated", in: fed, want: authModeFederated},
		{name: "refresh_token", in: authInputs{refreshToken: "r", refreshClientID: "cli", refreshTokenEndpoint: "https://t/token"}, want: authModeRefreshLogin},
		{
			name:    "refresh_token without its client",
			in:      authInputs{refreshToken: "r", refreshTokenEndpoint: "https://t/token"},
			wantErr: []string{"incomplete refresh_token", "XEMA_REFRESH_CLIENT_ID"},
		},
		{name: "none", in: authInputs{}, wantErr: []string{"no credential", "XEMA_TOKEN", "XEMA_CLIENT_ID", "XEMA_CLIENT_SECRET", "XEMA_TOKEN_ENDPOINT"}},
		{
			name:    "static token and client_credentials",
			in:      authInputs{token: "tok", clientID: "cid", clientSecret: "sec", tokenEndpoint: "https://t/token"},
			wantErr: []string{"several credentials", "static token", "client_credentials"},
		},
		{
			name:    "client_credentials and federated",
			in:      authInputs{clientID: "cid", clientSecret: "sec", tokenEndpoint: "https://t/token", servicePrincipalID: "sp-1", realm: "aura", oidcAudience: "a"},
			wantErr: []string{"several credentials", "client_credentials", "federated"},
		},
		{
			name:    "federated without its audience",
			in:      authInputs{servicePrincipalID: "sp-1", realm: "aura"},
			wantErr: []string{"incomplete federated", "XEMA_OIDC_AUDIENCE"},
		},
		{
			name:    "client_credentials without its secret",
			in:      authInputs{clientID: "cid", tokenEndpoint: "https://t/token"},
			wantErr: []string{"incomplete client_credentials", "XEMA_CLIENT_SECRET"},
		},
		{
			name:    "static token beside a stray client id",
			in:      authInputs{token: "tok", clientID: "cid"},
			wantErr: []string{"incomplete client_credentials", "XEMA_CLIENT_SECRET", "XEMA_TOKEN_ENDPOINT"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectAuthMode(tc.in)
			if len(tc.wantErr) == 0 {
				if err != nil || got != tc.want {
					t.Fatalf("mode = %q, err = %v; want %q", got, err, tc.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("mode = %q, want an error", got)
			}
			for _, part := range tc.wantErr {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q lacks %q", err, part)
				}
			}
		})
	}
}

func TestSelectAuthModeErrorNeverCarriesASecret(t *testing.T) {
	_, err := selectAuthMode(authInputs{token: "tok-VALUE", clientID: "cid-VALUE", clientSecret: "sec-VALUE", tokenEndpoint: "https://t/VALUE"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "VALUE") {
		t.Errorf("error carries an input value: %v", err)
	}
}

func TestFederatedTokenSourceNeedsTheGatewayAndAnAssertionSource(t *testing.T) {
	in := authInputs{servicePrincipalID: "sp-1", realm: "aura", oidcAudience: "xema-federation"}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	if _, err := in.tokenSource(authModeFederated, "", env(nil)); err == nil || !strings.Contains(err.Error(), envAPIBaseURL) {
		t.Errorf("without api_base_url: err = %v", err)
	}
	if _, err := in.tokenSource(authModeFederated, "https://api.example/api", env(nil)); err == nil || !strings.Contains(err.Error(), "XEMA_OIDC_TOKEN_FILE") {
		t.Errorf("without an assertion source: err = %v", err)
	}
	src, err := in.tokenSource(authModeFederated, "https://api.example/api", env(map[string]string{"XEMA_OIDC_TOKEN_FILE": "/tmp/t"}))
	if err != nil || src == nil {
		t.Errorf("source = %v, err = %v", src, err)
	}
}
