// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// redirectCallers are every place a credential is sent from. exchange runs one
// request against base and returns its error.
var redirectCallers = map[string]struct {
	token    bool
	exchange func(base string, hc *http.Client) error
}{
	"api": {exchange: func(base string, hc *http.Client) error {
		_, err := New(base, "org-1", "tok", hc).Read(context.Background(), "project", "p")
		return err
	}},
	"client credentials": {token: true, exchange: func(base string, hc *http.Client) error {
		source, err := NewClientCredentialsSource(ClientCredentialsConfig{
			ClientID: "id", ClientSecret: "secret", TokenEndpoint: base + "/token",
		}, hc)
		if err != nil {
			return err
		}
		_, err = source.Token()
		return err
	}},
	"refresh login": {token: true, exchange: func(base string, hc *http.Client) error {
		source, err := NewRefreshLoginSource(RefreshLoginConfig{
			ClientID: "id", RefreshToken: "refresh", TokenEndpoint: base + "/token",
		}, hc)
		if err != nil {
			return err
		}
		_, err = source.Token()
		return err
	}},
	"federation": {token: true, exchange: func(base string, hc *http.Client) error {
		source, err := NewFederatedSource(FederationConfig{
			APIBaseURL: base, Realm: "realm", PrincipalID: "sp", Assertions: fixedAssertion("assertion"),
		}, hc)
		if err != nil {
			return err
		}
		_, err = source.Token()
		return err
	}},
	"GitHub assertion": {token: true, exchange: func(base string, hc *http.Client) error {
		env := map[string]string{EnvGitHubRequestURL: base + "/token", EnvGitHubRequestToken: "request-token"}
		source, err := AssertionSourceFromEnv(func(k string) string { return env[k] }, "aud", hc)
		if err != nil {
			return err
		}
		_, err = source.Assertion(context.Background())
		return err
	}},
}

type fixedAssertion string

func (a fixedAssertion) Assertion(context.Context) (string, error) { return string(a), nil }

func TestRedirects(t *testing.T) {
	for name, caller := range redirectCallers {
		for target, followed := range map[string]bool{
			"same host":  true,
			"other host": !caller.token,
			"plain http": false,
			// The API client accepts plain http on loopback; a token request does not.
			"loopback http": !caller.token,
		} {
			t.Run(name+" to "+target, func(t *testing.T) {
				reached := false
				arrive := func(w http.ResponseWriter) {
					reached = true
					w.WriteHeader(http.StatusTeapot)
				}
				other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { arrive(w) }))
				defer other.Close()
				var location string
				secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/moved" {
						arrive(w)
						return
					}
					w.Header().Set("Location", location)
					w.WriteHeader(http.StatusTemporaryRedirect)
				}))
				defer secure.Close()
				location = map[string]string{
					"same host":     "/moved",
					"other host":    other.URL + "/moved",
					"plain http":    "http://plain.example.test/moved",
					"loopback http": "http://" + strings.TrimPrefix(secure.URL, "https://") + "/moved",
				}[target] + "?code=hidden"
				hc := secure.Client()
				inner := hc.Transport
				hc.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Scheme == "http" {
						reached = true
					}
					return inner.RoundTrip(r)
				})
				err := caller.exchange(secure.URL, hc)
				if err == nil || reached != followed {
					t.Fatalf("err = %v, reached = %v", err, reached)
				}
				if !followed && (!strings.Contains(err.Error(), "/moved refused") || strings.Contains(err.Error(), "hidden")) {
					t.Fatalf("refusal = %v", err)
				}
			})
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
