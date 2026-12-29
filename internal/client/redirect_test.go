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

func TestNoRedirectFromHTTPSToPlainHTTP(t *testing.T) {
	reached := false
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://plain.example.test"+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer secure.Close()
	base := secure.Client()
	inner := base.Transport
	base.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme == "http" {
			reached = true
		}
		return inner.RoundTrip(r)
	})
	c := New(secure.URL, "org-1", "tok", base)
	_, err := c.Read(context.Background(), "project", "p")
	if err == nil || !strings.Contains(err.Error(), "unencrypted") || reached {
		t.Fatalf("err = %v, reached = %v", err, reached)
	}
	source, err := NewClientCredentialsSource(ClientCredentialsConfig{
		ClientID: "id", ClientSecret: "secret", TokenEndpoint: secure.URL + "/token",
	}, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Token(); err == nil || reached {
		t.Fatalf("token exchange: err = %v, reached = %v", err, reached)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
