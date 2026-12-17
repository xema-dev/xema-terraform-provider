// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// counterAssertions yields a new assertion on every call.
type counterAssertions struct {
	mu sync.Mutex
	n  int
}

func (c *counterAssertions) Assertion(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return fmt.Sprintf("assertion-%d", c.n), nil
}

// identityServer is identity-api's exchange: it records each request and
// answers with a numbered service token living expiresIn seconds, or refuses.
type identityServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []federationRequest
	path     string
	refuse   bool
	keysDown bool
}

func newIdentityServer(t *testing.T, expiresIn int) *identityServer {
	t.Helper()
	is := &identityServer{}
	is.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req federationRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		is.mu.Lock()
		is.requests = append(is.requests, req)
		is.path = r.URL.Path
		n := len(is.requests)
		refuse := is.refuse
		keysDown := is.keysDown
		is.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if keysDown {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"ATTESTATION_KEYS_UNAVAILABLE","message":"retry"}}`))
			return
		}
		if refuse {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_grant","message":"invalid_grant"}}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"data":{"access_token":"svc-%d","token_type":"Bearer","expires_in":%d}}`, n, expiresIn)
	}))
	t.Cleanup(is.Close)
	return is
}

func newTestFederatedSource(t *testing.T, is *identityServer, assertions AssertionSource) oauth2.TokenSource {
	t.Helper()
	src, err := NewFederatedSource(FederationConfig{
		APIBaseURL:  is.URL + "/api/",
		Realm:       "aura",
		PrincipalID: "sp-1",
		Assertions:  assertions,
	}, is.Client())
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	return src
}

func TestFederatedSourceExchangesTheAssertion(t *testing.T) {
	is := newIdentityServer(t, 900)
	src := newTestFederatedSource(t, is, &counterAssertions{})

	tok, err := src.Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if tok.AccessToken != "svc-1" {
		t.Errorf("access token = %q", tok.AccessToken)
	}
	if is.path != "/api/identity-api/service-principal-federation/token" {
		t.Errorf("path = %q", is.path)
	}
	want := federationRequest{Realm: "aura", PrincipalID: "sp-1", Assertion: "assertion-1"}
	if len(is.requests) != 1 || is.requests[0] != want {
		t.Errorf("requests = %+v, want %+v", is.requests, want)
	}
}

func TestFederatedSourceReusesALiveToken(t *testing.T) {
	is := newIdentityServer(t, 900)
	src := newTestFederatedSource(t, is, &counterAssertions{})
	for range 3 {
		if _, err := src.Token(); err != nil {
			t.Fatalf("token: %v", err)
		}
	}
	if len(is.requests) != 1 {
		t.Errorf("exchanges = %d, want 1", len(is.requests))
	}
}

func TestFederatedSourceReExchangesAFreshAssertionAfterExpiry(t *testing.T) {
	// A 30 s token is inside the renewal margin, so the next call exchanges again.
	is := newIdentityServer(t, 30)
	src := newTestFederatedSource(t, is, &counterAssertions{})

	first, err := src.Token()
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := src.Token()
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if first.AccessToken != "svc-1" || second.AccessToken != "svc-2" {
		t.Errorf("tokens = %q, %q", first.AccessToken, second.AccessToken)
	}
	if len(is.requests) != 2 || is.requests[0].Assertion != "assertion-1" || is.requests[1].Assertion != "assertion-2" {
		t.Errorf("requests = %+v, want a fresh assertion per exchange", is.requests)
	}
}

func TestFederatedSourceSurfacesInvalidGrant(t *testing.T) {
	is := newIdentityServer(t, 900)
	is.refuse = true
	src := newTestFederatedSource(t, is, &counterAssertions{})

	_, err := src.Token()
	if !errors.Is(err, ErrFederationRefused) {
		t.Fatalf("err = %v, want ErrFederationRefused", err)
	}
	for _, part := range []string{"invalid_grant", "issuer", "subject", "audience"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error lacks %q: %v", part, err)
		}
	}
}

func TestFederatedSourceSurfacesAnAssertionFailure(t *testing.T) {
	is := newIdentityServer(t, 900)
	src := newTestFederatedSource(t, is, failingAssertions{})
	if _, err := src.Token(); err == nil || !strings.Contains(err.Error(), "CI OIDC token") || len(is.requests) != 0 {
		t.Errorf("err = %v, exchanges = %d", err, len(is.requests))
	}
}

type failingAssertions struct{}

func (failingAssertions) Assertion(context.Context) (string, error) {
	return "", errors.New("no token")
}

func TestFederatedSourceNeedsTheGateway(t *testing.T) {
	if _, err := NewFederatedSource(FederationConfig{}, nil); !errors.Is(err, ErrAPIBaseURLMissing) {
		t.Errorf("err = %v", err)
	}
}

func TestFederatedSourceFromGitHubExchangesEndToEnd(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"value":"gh-for-%s"}`, r.URL.Query().Get("audience"))
	}))
	defer gh.Close()
	is := newIdentityServer(t, 900)

	assertions, err := AssertionSourceFromEnv(envOf(map[string]string{
		EnvGitHubRequestURL: gh.URL, EnvGitHubRequestToken: "rt",
	}), "xema-federation", gh.Client())
	if err != nil {
		t.Fatalf("assertions: %v", err)
	}
	src := newTestFederatedSource(t, is, assertions)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer svc-1" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		writeData(w, Handle{Kind: "project", PhysicalID: "p-1", ManagedKey: "demo"})
	}))
	defer api.Close()

	c := New(api.URL, "org-1", "", api.Client()).WithTokenSource(src)
	if _, err := c.Create(context.Background(), "project", map[string]any{"name": "demo"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(is.requests) != 1 || is.requests[0].Assertion != "gh-for-xema-federation" {
		t.Errorf("exchange = %+v", is.requests)
	}
}

func TestFederatedSourceRefusesANonHTTPSGateway(t *testing.T) {
	if _, err := NewFederatedSource(FederationConfig{APIBaseURL: "http://api.example/api", Assertions: &counterAssertions{}}, nil); err == nil {
		t.Error("an http gateway was accepted")
	}
	if _, err := NewFederatedSource(FederationConfig{APIBaseURL: "https://api.example/api", Assertions: &counterAssertions{}}, nil); err != nil {
		t.Errorf("https gateway refused: %v", err)
	}
}

func TestAssertionSourceRefusesANonHTTPSGitHubURL(t *testing.T) {
	env := map[string]string{EnvGitHubRequestURL: "http://token.example/oidc", EnvGitHubRequestToken: "rt"}
	if _, err := AssertionSourceFromEnv(func(k string) string { return env[k] }, "aud", nil); err == nil {
		t.Error("an http assertion URL was accepted")
	}
}

func TestFederatedExchangeFollowsTheRequestContext(t *testing.T) {
	is := newIdentityServer(t, 900)
	src := newTestFederatedSource(t, is, &counterAssertions{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := src.(ContextTokenSource).TokenContext(ctx); err == nil {
		t.Error("a cancelled request context still produced a token")
	}
	if len(is.requests) != 0 {
		t.Errorf("the exchange was posted despite the cancelled context: %+v", is.requests)
	}
}

func TestFederatedSourceKeepsAValidTokenThroughATemporary503(t *testing.T) {
	is := newIdentityServer(t, 900)
	src := newTestFederatedSource(t, is, &counterAssertions{})
	first, err := src.Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	// Move the cached token into the renewal margin, still valid.
	src.(*cachedSource).tok.Expiry = time.Now().Add(30 * time.Second)
	is.mu.Lock()
	is.keysDown = true
	is.mu.Unlock()
	got, err := src.Token()
	if err != nil || got.AccessToken != first.AccessToken {
		t.Fatalf("token = %v, err = %v, want the still-valid token", got, err)
	}
	is.mu.Lock()
	is.keysDown = false
	is.mu.Unlock()
	next, err := src.Token()
	if err != nil || next.AccessToken == first.AccessToken {
		t.Errorf("next request token = %v, err = %v, want a refreshed token", next, err)
	}
}

func TestFederatedSourceSurfacesATemporary503WithoutAValidToken(t *testing.T) {
	is := newIdentityServer(t, 900)
	is.keysDown = true
	src := newTestFederatedSource(t, is, &counterAssertions{})
	if _, err := src.Token(); !errors.Is(err, ErrFederationTemporary) {
		t.Errorf("err = %v, want ErrFederationTemporary", err)
	}
}
