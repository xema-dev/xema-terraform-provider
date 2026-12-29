// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"golang.org/x/oauth2"
)

const (
	// serviceIdentityAPI is identity-api's gateway service name.
	serviceIdentityAPI = "identity-api"
	// federationTokenPath is the CI-token exchange route.
	federationTokenPath = "/service-principal-federation/token"
	// federationRenewMargin renews a federated token this long before it
	// expires, so a request never starts with a bearer about to lapse.
	federationRenewMargin = 60 * time.Second
)

// FederationConfig names the principal a CI pipeline acts as and where its
// OIDC token is exchanged.
type FederationConfig struct {
	// APIBaseURL is the gateway base URL; identity-api is reached at
	// `<APIBaseURL>/identity-api/service-principal-federation/token`.
	APIBaseURL  string
	Realm       string
	PrincipalID string
	Assertions  AssertionSource
}

// federationRequest is identity-api's FederatedTokenRequestDto.
type federationRequest struct {
	Realm       string `json:"realm"`
	PrincipalID string `json:"principalId"`
	Assertion   string `json:"assertion"`
}

// federationResponse is the `data` of identity-api's FederatedTokenResponseDto.
type federationResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

// ErrFederationRefused is the exchange's one refusal, `invalid_grant`: the CI
// token was not admitted for the principal, whatever the cause. The server
// never says which claim failed.
var ErrFederationRefused = errors.New("identity-api refused the CI token (400 invalid_grant): check that the " +
	"principal's federated credential matches the token's issuer, subject, audience and pinned claims, that the realm " +
	"declares the CI issuer for the audience in use, and that the token is fresh")

// ErrFederationTemporary is identity-api's 503 ATTESTATION_KEYS_UNAVAILABLE: the
// CI issuer's key set could not be read, so the assertion was not judged. It is
// retryable; the source keeps serving a still-valid token and tries again on
// the next request.
var ErrFederationTemporary = errors.New("identity-api could not read the CI issuer's keys (503 ATTESTATION_KEYS_UNAVAILABLE): " +
	"a temporary condition, retry shortly")

// NewFederatedSource returns a token source that exchanges a fresh CI assertion
// at identity-api for a service token, and exchanges again before it expires.
// httpClient is used for the exchange; nil uses a client with a bounded timeout.
func NewFederatedSource(cfg FederationConfig, httpClient *http.Client) (oauth2.TokenSource, error) {
	if cfg.APIBaseURL == "" {
		return nil, ErrAPIBaseURLMissing
	}
	if err := RequireHTTPS("api_base_url", cfg.APIBaseURL); err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: tokenRequestTimeout}
	}
	httpClient = leavingTheTokenHost(httpClient)
	exchange := &federatedExchange{
		url:         joinServiceURL(cfg.APIBaseURL, serviceIdentityAPI, federationTokenPath),
		realm:       cfg.Realm,
		principalID: cfg.PrincipalID,
		assertions:  cfg.Assertions,
		http:        httpClient,
	}
	return &cachedSource{fetch: exchange.token, margin: federationRenewMargin}, nil
}

type federatedExchange struct {
	url         string
	realm       string
	principalID string
	assertions  AssertionSource
	http        *http.Client
}

// token fetches a new assertion and exchanges it, under the request's context.
// It is called only when the cached service token is gone or within the
// renewal margin. The assertion is fetched fresh on every exchange. The
// timeout bounds the two external calls (assertion, exchange) when the
// caller's context has no deadline.
func (e *federatedExchange) token(parent context.Context) (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(parent, 2*tokenRequestTimeout)
	defer cancel()

	assertion, err := e.assertions.Assertion(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch the CI OIDC token: %w", err)
	}
	body, err := json.Marshal(federationRequest{Realm: e.realm, PrincipalID: e.principalID, Assertion: assertion})
	if err != nil {
		return nil, fmt.Errorf("marshal the federation request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build the federation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call identity-api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read the federation answer: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable && bytes.Contains(raw, []byte("ATTESTATION_KEYS_UNAVAILABLE")):
		return nil, ErrFederationTemporary
	case resp.StatusCode == http.StatusBadRequest:
		return nil, ErrFederationRefused
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("identity-api federation exchange failed: status %d", resp.StatusCode)
	}
	var env struct {
		Data federationResponse `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Data.AccessToken == "" || env.Data.ExpiresIn <= 0 {
		return nil, errors.New("identity-api's federation answer carries no access token and lifetime")
	}
	return &oauth2.Token{
		AccessToken: env.Data.AccessToken,
		TokenType:   "Bearer",
		Expiry:      time.Now().Add(time.Duration(env.Data.ExpiresIn) * time.Second),
	}, nil
}
