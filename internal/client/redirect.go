// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// refusingDowngrade returns a copy of httpClient that follows no redirect from
// https to a URL RequireHTTPS refuses: Go keeps the Authorization header on a
// redirect to the same host whatever the scheme, so the credential would travel
// unencrypted.
func refusingDowngrade(httpClient *http.Client) *http.Client {
	return refusingRedirects(httpClient, func(from, to *neturl.URL) error {
		if from.Scheme != "https" {
			return nil
		}
		return RequireHTTPS("the redirect target", to.String())
	})
}

// leavingTheTokenHost returns a copy of httpClient for a token request: it
// follows a redirect only to the same host over https. A 307 or 308 sends the
// body again, with the client secret, refresh token or CI assertion in it.
func leavingTheTokenHost(httpClient *http.Client) *http.Client {
	return refusingRedirects(httpClient, func(from, to *neturl.URL) error {
		if to.Scheme != "https" || !strings.EqualFold(from.Hostname(), to.Hostname()) || portOf(from) != portOf(to) {
			return errors.New("a token request follows a redirect only to the same host over https")
		}
		return nil
	})
}

func portOf(u *neturl.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

// refusingRedirects returns a copy of httpClient that fails a redirect refuse
// rejects; from is the URL of the first request. It judges the answer in the
// transport because an error from CheckRedirect makes net/http quote the raw
// Location, whose query may carry a credential.
func refusingRedirects(httpClient *http.Client, refuse func(from, to *neturl.URL) error) *http.Client {
	guarded := *httpClient
	next := httpClient.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	guarded.Transport = &redirectGuard{next: next, refuse: refuse}
	return &guarded
}

type redirectGuard struct {
	next   http.RoundTripper
	refuse func(from, to *neturl.URL) error
}

func (g *redirectGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := g.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return resp, nil
	}
	location := resp.Header.Get("Location")
	if location == "" {
		return resp, nil
	}
	first := req
	for first.Response != nil && first.Response.Request != nil {
		first = first.Response.Request
	}
	to, err := req.URL.Parse(location)
	if err != nil {
		_ = resp.Body.Close()
		return nil, errors.New("redirect refused: its Location is not a URL")
	}
	if err := g.refuse(first.URL, to); err != nil {
		_ = resp.Body.Close()
		shown := *to
		shown.User, shown.RawQuery, shown.ForceQuery, shown.Fragment, shown.RawFragment = nil, "", false, "", ""
		return nil, fmt.Errorf("redirect to %s refused: %w", shown.String(), err)
	}
	// The next hop reads the first URL from this chain.
	if resp.Request == nil {
		resp.Request = req
	}
	return resp, nil
}
