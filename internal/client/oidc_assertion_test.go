// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestGitHubAssertionRequestsTheAudience(t *testing.T) {
	var mu sync.Mutex
	var gotAuth, gotAudience, gotKeep string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotAudience = r.URL.Query().Get("audience")
		gotKeep = r.URL.Query().Get("keep")
		mu.Unlock()
		_, _ = w.Write([]byte(`{"value":"gh-jwt"}`))
	}))
	defer gh.Close()

	src, err := AssertionSourceFromEnv(envOf(map[string]string{
		EnvGitHubRequestURL:   gh.URL + "/token?keep=1",
		EnvGitHubRequestToken: "request-secret",
	}), "xema-federation", gh.Client())
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	got, err := src.Assertion(context.Background())
	if err != nil || got != "gh-jwt" {
		t.Fatalf("assertion = %q, err = %v", got, err)
	}
	if gotAuth != "Bearer request-secret" || gotAudience != "xema-federation" || gotKeep != "1" {
		t.Errorf("auth = %q, audience = %q, keep = %q", gotAuth, gotAudience, gotKeep)
	}
}

func TestGitHubAssertionRefusalNeverCarriesTheRequestToken(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer gh.Close()
	src, _ := AssertionSourceFromEnv(envOf(map[string]string{
		EnvGitHubRequestURL: gh.URL, EnvGitHubRequestToken: "request-secret",
	}), "aud", gh.Client())
	_, err := src.Assertion(context.Background())
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "request-secret") {
		t.Errorf("err = %v", err)
	}
}

func TestFileAssertionIsReadFreshEveryCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oidc")
	if err := os.WriteFile(path, []byte("jwt-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := AssertionSourceFromEnv(envOf(map[string]string{EnvOIDCTokenFile: path}), "aud", nil)
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	first, err := src.Assertion(context.Background())
	if err != nil || first != "jwt-1" {
		t.Fatalf("first = %q, err = %v", first, err)
	}
	if err := os.WriteFile(path, []byte("jwt-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := src.Assertion(context.Background())
	if err != nil || second != "jwt-2" {
		t.Errorf("second = %q, err = %v; a rewritten file must be read again", second, err)
	}
}

func TestFileAssertionRefusesMissingAndEmptyFiles(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"missing": filepath.Join(dir, "none"), "empty": empty} {
		src, _ := AssertionSourceFromEnv(envOf(map[string]string{EnvOIDCTokenFile: path}), "aud", nil)
		if _, err := src.Assertion(context.Background()); err == nil {
			t.Errorf("%s file: expected an error", name)
		}
	}
}

func TestAssertionSourceOrderAndRefusals(t *testing.T) {
	t.Run("GitHub wins over a file", func(t *testing.T) {
		src, err := AssertionSourceFromEnv(envOf(map[string]string{
			EnvGitHubRequestURL: "https://gh/t", EnvGitHubRequestToken: "x", EnvOIDCTokenFile: "/f",
		}), "aud", nil)
		if _, ok := src.(*githubAssertion); err != nil || !ok {
			t.Errorf("source = %T, err = %v", src, err)
		}
	})
	t.Run("half of GitHub is refused naming both variables", func(t *testing.T) {
		_, err := AssertionSourceFromEnv(envOf(map[string]string{EnvGitHubRequestURL: "https://gh/t", EnvOIDCTokenFile: "/f"}), "aud", nil)
		if err == nil || !strings.Contains(err.Error(), EnvGitHubRequestToken) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("no source names every way", func(t *testing.T) {
		_, err := AssertionSourceFromEnv(envOf(nil), "aud", nil)
		if err == nil || !strings.Contains(err.Error(), EnvOIDCTokenFile) || !strings.Contains(err.Error(), EnvGitHubRequestURL) {
			t.Errorf("err = %v", err)
		}
	})
}
