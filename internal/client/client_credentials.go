// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// PlatformScope is the scope every machine token requests: without it the
// token has no control-plane audience and every call is refused with 401.
const PlatformScope = "audience:platform"

// tokenRequestTimeout bounds one call to a token endpoint, an external service.
const tokenRequestTimeout = 30 * time.Second

// ClientCredentialsConfig is a service principal's OAuth client and the token
// endpoint it authenticates at.
type ClientCredentialsConfig struct {
	ClientID      string
	ClientSecret  string
	TokenEndpoint string
}

// NewClientCredentialsSource returns a token source that mints a service token
// with the client_credentials grant and mints a new one before the current one
// expires, so every request carries a live bearer. httpClient is used for the
// token endpoint; nil uses a client with a bounded timeout.
func NewClientCredentialsSource(cfg ClientCredentialsConfig, httpClient *http.Client) oauth2.TokenSource {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: tokenRequestTimeout}
	}
	oc := clientcredentials.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		TokenURL:     cfg.TokenEndpoint,
		Scopes:       []string{PlatformScope},
	}
	// The context carries the HTTP client for the whole life of the source; it
	// is never cancelled, as the source outlives the provider's configure call.
	return oc.TokenSource(context.WithValue(context.Background(), oauth2.HTTPClient, httpClient))
}
