// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"golang.org/x/oauth2"
)

// refreshLoginRenewMargin renews the access token this long before it expires.
const refreshLoginRenewMargin = 30 * time.Second

// RefreshLoginConfig is a person's login: the refresh token the device or
// browser login returned, the realm's public client it was issued to, and the
// token endpoint it is exchanged at.
type RefreshLoginConfig struct {
	ClientID      string
	RefreshToken  string
	TokenEndpoint string
}

// ErrLoginRefresh is the error of a refresh the identity provider refused or
// could not answer: the login has ended and the person logs in again.
var ErrLoginRefresh = errors.New("the login could not be refreshed")

// NewRefreshLoginSource returns a token source for a person's login: it
// exchanges the refresh token for an access token and exchanges again before
// that token expires, so every request carries a live bearer. A refresh token
// the server rotates is kept for the next exchange. A refused exchange is an
// error wrapping ErrLoginRefresh, never a silent retry with the old token. The
// token endpoint must be https (a loopback host excepted).
func NewRefreshLoginSource(cfg RefreshLoginConfig, httpClient *http.Client) (oauth2.TokenSource, error) {
	if err := RequireHTTPS("refresh_token_endpoint", cfg.TokenEndpoint); err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: tokenRequestTimeout}
	}
	httpClient = leavingTheTokenHost(httpClient)
	oc := &oauth2.Config{
		ClientID: cfg.ClientID,
		Endpoint: oauth2.Endpoint{TokenURL: cfg.TokenEndpoint, AuthStyle: oauth2.AuthStyleInParams},
	}
	refresh := cfg.RefreshToken
	return &cachedSource{
		margin: refreshLoginRenewMargin,
		fetch: func(ctx context.Context) (*oauth2.Token, error) {
			// An already expired seed forces the exchange; fetch runs under
			// the source's lock, so refresh is never read concurrently.
			seed := &oauth2.Token{RefreshToken: refresh, Expiry: time.Unix(1, 0)}
			tok, err := oc.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, httpClient), seed).Token()
			if err != nil {
				return nil, fmt.Errorf("%w: the refresh token was refused or the token endpoint did not answer (log in again): %v", ErrLoginRefresh, err)
			}
			if tok.RefreshToken != "" {
				refresh = tok.RefreshToken
			}
			return tok, nil
		},
	}, nil
}
