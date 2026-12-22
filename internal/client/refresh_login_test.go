// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// refreshServer is a token endpoint for the refresh_token grant that rotates
// the refresh token and refuses one it did not issue.
type refreshServer struct {
	*httptest.Server
	mu    sync.Mutex
	calls int
	valid string
}

func newRefreshServer(t *testing.T, first string, expiresIn int) *refreshServer {
	t.Helper()
	rs := &refreshServer{valid: first}
	rs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		rs.mu.Lock()
		defer rs.mu.Unlock()
		if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != rs.valid {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		rs.calls++
		rs.valid = fmt.Sprintf("refresh-%d", rs.calls+1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"access-%d","token_type":"Bearer","expires_in":%d,"refresh_token":%q}`, rs.calls, expiresIn, rs.valid)
	}))
	t.Cleanup(rs.Close)
	return rs
}

func TestRefreshLoginRefreshesAnExpiringTokenMidPoll(t *testing.T) {
	// Each token lives 5 s, inside the renewal margin: every request needs a
	// fresh one, as a poll that outlasts the token life does.
	rs := newRefreshServer(t, "refresh-1", 5)
	src, err := NewRefreshLoginSource(RefreshLoginConfig{ClientID: "cli", RefreshToken: "refresh-1", TokenEndpoint: rs.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.Header.Get("Authorization")] = true
		_, _ = fmt.Fprint(w, `{"data":{}}`)
	}))
	defer api.Close()
	c := New(api.URL, "org-1", "", nil).WithTokenSource(src)
	for i := 0; i < 3; i++ {
		if err := c.doURL(t.Context(), http.MethodGet, api.URL+"/poll", nil, nil); err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
	}
	for _, want := range []string{"Bearer access-1", "Bearer access-2", "Bearer access-3"} {
		if !seen[want] {
			t.Errorf("no request carried %q; saw %v", want, seen)
		}
	}
}

func TestRefreshLoginKeepsAValidTokenAndRotatesTheRefreshToken(t *testing.T) {
	rs := newRefreshServer(t, "refresh-1", 3600)
	src, _ := NewRefreshLoginSource(RefreshLoginConfig{ClientID: "cli", RefreshToken: "refresh-1", TokenEndpoint: rs.URL}, nil)
	for i := 0; i < 3; i++ {
		tok, err := src.Token()
		if err != nil || tok.AccessToken != "access-1" {
			t.Fatalf("token = %v, err = %v", tok, err)
		}
	}
	if rs.calls != 1 {
		t.Errorf("exchanges = %d, want 1", rs.calls)
	}
}

func TestRefreshLoginUsesTheRotatedRefreshToken(t *testing.T) {
	rs := newRefreshServer(t, "refresh-1", 5)
	src, _ := NewRefreshLoginSource(RefreshLoginConfig{ClientID: "cli", RefreshToken: "refresh-1", TokenEndpoint: rs.URL}, nil)
	for i := 1; i <= 2; i++ {
		tok, err := src.Token()
		if err != nil || tok.AccessToken != fmt.Sprintf("access-%d", i) {
			t.Fatalf("exchange %d: token = %v, err = %v", i, tok, err)
		}
	}
}

func TestRefreshLoginRefusalIsAClearErrorNamingTheLogin(t *testing.T) {
	rs := newRefreshServer(t, "refresh-1", 3600)
	src, _ := NewRefreshLoginSource(RefreshLoginConfig{ClientID: "cli", RefreshToken: "revoked", TokenEndpoint: rs.URL}, nil)
	_, err := src.Token()
	if !errors.Is(err, ErrLoginRefresh) || !strings.Contains(err.Error(), "log in again") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "revoked") {
		t.Errorf("error carries the refresh token: %v", err)
	}
}

func TestRefreshLoginRefusesANonHTTPSEndpoint(t *testing.T) {
	if _, err := NewRefreshLoginSource(RefreshLoginConfig{ClientID: "c", RefreshToken: "r", TokenEndpoint: "http://idp.example/token"}, nil); err == nil {
		t.Fatal("want an error")
	}
}

func TestClientCredentialsRefreshesAnExpiringTokenMidPoll(t *testing.T) {
	ts := newTokenServer(t, 5)
	src := mustClientCredentialsSource(t, ClientCredentialsConfig{ClientID: "cid", ClientSecret: "sec", TokenEndpoint: ts.URL}, nil)
	var mu sync.Mutex
	seen := map[string]bool{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Header.Get("Authorization")] = true
		mu.Unlock()
		_, _ = fmt.Fprint(w, `{"data":{}}`)
	}))
	defer api.Close()
	c := New(api.URL, "org-1", "", nil).WithTokenSource(src)
	for i := 0; i < 3; i++ {
		if err := c.doURL(t.Context(), http.MethodGet, api.URL+"/poll", nil, nil); err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
	}
	for _, want := range []string{"Bearer minted-1", "Bearer minted-2", "Bearer minted-3"} {
		if !seen[want] {
			t.Errorf("no request carried %q; saw %v", want, seen)
		}
	}
}
