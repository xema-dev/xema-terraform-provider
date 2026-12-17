// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// tokenServer is an OAuth token endpoint that counts mints and numbers each
// token. A token that lives expiresIn seconds is within the source's renewal
// margin when expiresIn is small, so the next request mints again.
type tokenServer struct {
	*httptest.Server
	mu     sync.Mutex
	mints  int
	form   map[string]string
	header string
}

func newTokenServer(t *testing.T, expiresIn int) *tokenServer {
	t.Helper()
	ts := &tokenServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		ts.mu.Lock()
		ts.mints++
		n := ts.mints
		ts.form = map[string]string{
			"grant_type": r.PostForm.Get("grant_type"),
			"scope":      r.PostForm.Get("scope"),
		}
		ts.header = r.Header.Get("Authorization")
		ts.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"minted-%d","token_type":"Bearer","expires_in":%d}`, n, expiresIn)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func (ts *tokenServer) count() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.mints
}

func TestClientCredentialsSourceRequestsPlatformScope(t *testing.T) {
	ts := newTokenServer(t, 3600)
	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: ts.URL}, nil)

	tok, err := src.Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if tok.AccessToken != "minted-1" {
		t.Errorf("access token = %q", tok.AccessToken)
	}
	if ts.form["grant_type"] != "client_credentials" || ts.form["scope"] != "audience:platform" {
		t.Errorf("form = %v", ts.form)
	}
}

func TestClientCredentialsSourceReusesALiveToken(t *testing.T) {
	ts := newTokenServer(t, 3600)
	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: ts.URL}, nil)

	for range 3 {
		if _, err := src.Token(); err != nil {
			t.Fatalf("token: %v", err)
		}
	}
	if got := ts.count(); got != 1 {
		t.Errorf("mints = %d, want 1 (a live token is reused)", got)
	}
}

func TestClientCredentialsSourceReMintsAfterExpiry(t *testing.T) {
	ts := newTokenServer(t, 1)
	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: ts.URL}, nil)

	first, err := src.Token()
	if err != nil {
		t.Fatalf("first token: %v", err)
	}
	second, err := src.Token()
	if err != nil {
		t.Fatalf("second token: %v", err)
	}
	if first.AccessToken == second.AccessToken || ts.count() != 2 {
		t.Errorf("tokens %q then %q after %d mints: an expired token must be minted again", first.AccessToken, second.AccessToken, ts.count())
	}
}

func TestClientInjectsAFreshBearerOnEveryRequest(t *testing.T) {
	ts := newTokenServer(t, 1)
	var mu sync.Mutex
	var auths []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		writeData(w, Handle{Kind: "project", PhysicalID: "p-1", ManagedKey: "demo"})
	}))
	defer api.Close()

	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: ts.URL}, nil)
	c := New(api.URL, "org-1", "", api.Client()).WithTokenSource(src)
	for range 2 {
		if _, err := c.Create(context.Background(), "project", map[string]any{"name": "demo"}); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if len(auths) != 2 || auths[0] != "Bearer minted-1" || auths[1] != "Bearer minted-2" {
		t.Errorf("authorization headers = %v, want a freshly minted bearer per request", auths)
	}
}

func TestClientSurfacesATokenMintFailure(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer bad.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the API must not be called without a bearer")
	}))
	defer api.Close()

	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: bad.URL}, nil)
	c := New(api.URL, "org-1", "", api.Client()).WithTokenSource(src)
	if _, err := c.Create(context.Background(), "project", map[string]any{}); err == nil {
		t.Fatal("expected the token failure to be returned")
	}
}

func mustClientCredentialsSource(t *testing.T, cfg ClientCredentialsConfig, httpClient *http.Client) oauth2.TokenSource {
	t.Helper()
	src, err := NewClientCredentialsSource(cfg, httpClient)
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	return src
}

func TestClientCredentialsSourceRefusesANonHTTPSEndpoint(t *testing.T) {
	for _, endpoint := range []string{"http://idp.example/token", "ftp://idp.example/token", "idp.example/token", "http://127.0.0.1.evil.example/token"} {
		if _, err := NewClientCredentialsSource(ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: endpoint}, nil); err == nil {
			t.Errorf("endpoint %q accepted, want a refusal", endpoint)
		}
	}
	for _, endpoint := range []string{"https://idp.example/token", "http://localhost:8080/token", "http://127.0.0.1:1/token", "http://[::1]:1/token"} {
		if _, err := NewClientCredentialsSource(ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: endpoint}, nil); err != nil {
			t.Errorf("endpoint %q refused: %v", endpoint, err)
		}
	}
}

func TestClientCredentialsSourceAcceptsATLSEndpoint(t *testing.T) {
	var hits int
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"t","token_type":"Bearer","expires_in":900}`))
	}))
	defer tls.Close()
	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: tls.URL}, tls.Client())
	if tok, err := src.Token(); err != nil || tok.AccessToken != "t" || hits != 1 {
		t.Errorf("token = %v, err = %v, hits = %d", tok, err, hits)
	}
}

func TestClientCredentialsMintFollowsTheRequestContext(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(release)
	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: slow.URL}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := src.(ContextTokenSource).TokenContext(ctx); done <- err }()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("expected the cancelled mint to fail")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the token call ignored the cancelled context")
	}
}
