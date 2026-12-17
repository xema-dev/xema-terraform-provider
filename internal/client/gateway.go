// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// The gateway service names a service is reached under. They are the
// ServiceName values of the xema CLI's service registry
// (repos/xema-base kernel service-registry, service-names.ts).
const (
	serviceAuthorizationAPI = "authorization-api"
	serviceBiomeHostAPI     = "biome-host-api"
)

// ErrAPIBaseURLMissing is returned by a call that goes through the gateway when
// the provider has no `api_base_url`.
var ErrAPIBaseURLMissing = errors.New("the `api_base_url` provider attribute (or the XEMA_API_BASE_URL " +
	"environment variable) is not set: it is the gateway base URL this resource reaches its service through")

// WithAPIBaseURL sets the gateway base URL the resources that live outside the
// control plane (standing grants, service consent) reach their service through.
// Empty leaves them unavailable. It returns c.
func (c *Client) WithAPIBaseURL(apiBaseURL string) *Client {
	c.apiBaseURL = strings.TrimRight(apiBaseURL, "/")
	return c
}

// serviceURL is `<api base url>/<service name><path>`, the one route shape the
// gateway serves. It is the join of the xema CLI's serviceBaseUrl/serviceUrl
// for gateway routing (repos/xema-base cli/src/lib/control-plane.ts), so both
// tools agree. path starts with "/".
func (c *Client) serviceURL(service, path string) (string, error) {
	if c.apiBaseURL == "" {
		return "", ErrAPIBaseURLMissing
	}
	return joinServiceURL(c.apiBaseURL, service, path), nil
}

// joinServiceURL is `<api base url>/<service name><path>`; any trailing slash
// of the base is trimmed.
func joinServiceURL(apiBaseURL, service, path string) string {
	return strings.TrimRight(apiBaseURL, "/") + "/" + service + path
}

func (c *Client) doService(ctx context.Context, method, service, path string, body any, out any) error {
	u, err := c.serviceURL(service, path)
	if err != nil {
		return err
	}
	err = c.doURL(ctx, method, u, body, out)
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		apiErr.Service = service
	}
	return err
}

// ServiceConsent is the consent right lent to a service principal.
type ServiceConsent struct {
	OrgID           string `json:"orgId"`
	Principal       string `json:"principal"`
	LenderSubjectID string `json:"lenderSubjectId"`
	DelegationState string `json:"delegationState"`
	LentAt          string `json:"lentAt"`
	// RunRootApproval is who approves the run root of the installations the
	// principal's pipeline applies ("pipeline" or "person"); empty when the API
	// does not state it.
	RunRootApproval string `json:"runRootApproval,omitempty"`
}

func (c *Client) serviceConsentPath(principal string) (string, error) {
	if c.org == "" {
		return "", fmt.Errorf("a service consent needs the provider `org`")
	}
	return "/orgs/" + neturl.PathEscape(c.org) + "/service-consents/" + neturl.PathEscape(principal), nil
}

// LendServiceConsent lends the caller's consent right to principal
// (PUT /orgs/{orgId}/service-consents/{principal}, serviceConsent.lend). The API
// admits only a person's own user token; its refusal is returned as is. A
// non-empty runRootApproval is sent as `runRootApproval`; empty sends no body.
func (c *Client) LendServiceConsent(ctx context.Context, principal, runRootApproval string) (*ServiceConsent, error) {
	p, err := c.serviceConsentPath(principal)
	if err != nil {
		return nil, err
	}
	var body any
	if runRootApproval != "" {
		body = map[string]string{"runRootApproval": runRootApproval}
	}
	var out ServiceConsent
	if err := c.doService(ctx, http.MethodPut, serviceBiomeHostAPI, p, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeServiceConsent ends the lend (DELETE the same path, serviceConsent.revoke).
func (c *Client) RevokeServiceConsent(ctx context.Context, principal string) error {
	p, err := c.serviceConsentPath(principal)
	if err != nil {
		return err
	}
	return c.doService(ctx, http.MethodDelete, serviceBiomeHostAPI, p, nil, nil)
}
