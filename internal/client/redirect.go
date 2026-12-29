// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"errors"
	"net/http"
)

// maxRedirects is net/http's own bound, which setting CheckRedirect replaces.
const maxRedirects = 10

// refusingDowngrade returns a copy of httpClient that follows no redirect from
// https to a URL RequireHTTPS refuses: Go keeps the Authorization header on a
// redirect to the same host whatever the scheme, so the credential would travel
// unencrypted.
func refusingDowngrade(httpClient *http.Client) *http.Client {
	guarded := *httpClient
	inner := httpClient.CheckRedirect
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if via[0].URL.Scheme == "https" {
			if err := RequireHTTPS("the redirect target", req.URL.String()); err != nil {
				return err
			}
		}
		if inner != nil {
			return inner(req, via)
		}
		if len(via) >= maxRedirects {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &guarded
}
