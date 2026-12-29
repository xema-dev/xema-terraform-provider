// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"strings"
)

// Environment variables that locate the CI platform's OIDC token.
const (
	// EnvGitHubRequestURL and EnvGitHubRequestToken are set by GitHub Actions
	// for a job with `permissions: id-token: write`.
	EnvGitHubRequestURL   = "ACTIONS_ID_TOKEN_REQUEST_URL"
	EnvGitHubRequestToken = "ACTIONS_ID_TOKEN_REQUEST_TOKEN"
	// EnvOIDCTokenFile names a file holding a ready OIDC token.
	EnvOIDCTokenFile = "XEMA_OIDC_TOKEN_FILE"
)

// AssertionSource yields a CI platform's OIDC token. Every call returns a
// fresh one: a federated exchange never replays an assertion.
type AssertionSource interface {
	Assertion(ctx context.Context) (string, error)
}

// AssertionSourceFromEnv picks where the CI assertion comes from, in order:
// GitHub Actions (both request variables), then a token file. The audience is
// the one the realm declares for the CI issuer; it is requested from GitHub
// and is the file's responsibility otherwise.
func AssertionSourceFromEnv(getenv func(string) string, audience string, httpClient *http.Client) (AssertionSource, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: tokenRequestTimeout}
	}
	httpClient = leavingTheTokenHost(httpClient)
	requestURL, requestToken := getenv(EnvGitHubRequestURL), getenv(EnvGitHubRequestToken)
	switch {
	case requestURL != "" && requestToken != "":
		if err := RequireHTTPS(EnvGitHubRequestURL, requestURL); err != nil {
			return nil, err
		}
		return &githubAssertion{requestURL: requestURL, requestToken: requestToken, audience: audience, http: httpClient}, nil
	case requestURL != "" || requestToken != "":
		return nil, fmt.Errorf("GitHub Actions OIDC needs both %s and %s: grant the job `permissions: id-token: write`",
			EnvGitHubRequestURL, EnvGitHubRequestToken)
	}
	if path := getenv(EnvOIDCTokenFile); path != "" {
		return fileAssertion{path: path}, nil
	}
	return nil, fmt.Errorf("no CI OIDC token source: run in GitHub Actions with `permissions: id-token: write` (%s and %s), or set %s to a file holding the token",
		EnvGitHubRequestURL, EnvGitHubRequestToken, EnvOIDCTokenFile)
}

// githubAssertion asks the GitHub Actions OIDC endpoint for a token bound to
// the audience.
type githubAssertion struct {
	requestURL   string
	requestToken string
	audience     string
	http         *http.Client
}

func (g *githubAssertion) Assertion(ctx context.Context) (string, error) {
	u, err := neturl.Parse(g.requestURL)
	if err != nil {
		return "", fmt.Errorf("%s is not a URL", EnvGitHubRequestURL)
	}
	q := u.Query()
	q.Set("audience", g.audience)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", fmt.Errorf("build GitHub OIDC request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+g.requestToken)
	req.Header.Set("Accept", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request the GitHub OIDC token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponseBytes))
	if err != nil {
		return "", fmt.Errorf("read the GitHub OIDC token: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub refused the OIDC token request: status %d", resp.StatusCode)
	}
	var body struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Value == "" {
		return "", errors.New("GitHub's OIDC answer carries no token value")
	}
	return body.Value, nil
}

// fileAssertion reads the token from a file on every call, so a rotating file
// (a projected volume, a step that rewrites it) is always current.
type fileAssertion struct{ path string }

func (f fileAssertion) Assertion(context.Context) (string, error) {
	raw, err := os.ReadFile(f.path)
	if err != nil {
		return "", fmt.Errorf("read the OIDC token file %s=%q: %w", EnvOIDCTokenFile, f.path, err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", fmt.Errorf("the OIDC token file %s=%q is empty", EnvOIDCTokenFile, f.path)
	}
	return token, nil
}

// maxTokenResponseBytes bounds a token answer read into memory.
const maxTokenResponseBytes = 1 << 20
