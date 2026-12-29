// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// ContextTokenSource is a token source that honours the caller's context:
// Terraform's cancellation and deadline reach the token call. oauth2's own
// TokenSource has no context, so the sources of this package implement this
// too, and the client prefers it on every request.
type ContextTokenSource interface {
	oauth2.TokenSource
	TokenContext(ctx context.Context) (*oauth2.Token, error)
}

// cachedSource caches the token fetch returns and fetches again once it is
// within margin of its expiry. The fetch runs under the caller's context.
type cachedSource struct {
	fetch  func(ctx context.Context) (*oauth2.Token, error)
	margin time.Duration

	mu  sync.Mutex
	tok *oauth2.Token
}

func (s *cachedSource) TokenContext(ctx context.Context) (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok != nil && s.tok.AccessToken != "" && (s.tok.Expiry.IsZero() || time.Now().Add(s.margin).Before(s.tok.Expiry)) {
		return s.tok, nil
	}
	tok, err := s.fetch(ctx)
	if err != nil {
		// A retryable refusal while the current token is still valid is not
		// a failure: serve it, and the next request tries the refresh again.
		if errors.Is(err, ErrFederationTemporary) && s.tok != nil && s.tok.AccessToken != "" && time.Now().Before(s.tok.Expiry) {
			return s.tok, nil
		}
		return nil, err
	}
	s.tok = tok
	return tok, nil
}

// Token is the oauth2.TokenSource form, for a caller with no context. It is
// bounded because the token call is to an external service.
func (s *cachedSource) Token() (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*tokenRequestTimeout)
	defer cancel()
	return s.TokenContext(ctx)
}

// RequireHTTPS refuses a URL that is not https, since the bearer token, client
// secret or CI assertion sent to it would otherwise travel unencrypted. A loopback host
// is the one exception, so a local test server works.
func RequireHTTPS(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s is not a valid URL: %s", name, "<invalid URL>")
	}
	if strings.EqualFold(u.Scheme, "https") {
		return nil
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		if strings.EqualFold(u.Scheme, "http") {
			return nil
		}
	}
	return fmt.Errorf("%s must be an https URL (got scheme %q): the credential sent to it would travel unencrypted", name, u.Scheme)
}
