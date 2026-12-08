// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strconv"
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
	return c.apiBaseURL + "/" + service + path, nil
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

// StandingGrant is a capability grant as the authorization-api answers it.
type StandingGrant struct {
	ID                  string         `json:"id"`
	OrgID               *string        `json:"orgId"`
	SubjectKind         string         `json:"subjectKind"`
	SubjectRef          string         `json:"subjectRef"`
	Capability          string         `json:"capability"`
	Environment         string         `json:"environment"`
	Constraints         map[string]any `json:"constraints"`
	Where               map[string]any `json:"where"`
	RequiresApproval    bool           `json:"requiresApproval"`
	CredentialBindingID *string        `json:"credentialBindingId"`
	RevokedAt           *string        `json:"revokedAt"`
}

// grantListPageSize is the largest page the grants list admits.
const grantListPageSize = 200

// CreateStandingGrant writes a standing grant
// (POST /bff/org-admin/grants/standing, orgAdmin.grant.createStanding).
func (c *Client) CreateStandingGrant(ctx context.Context, body map[string]any) (*StandingGrant, error) {
	var g StandingGrant
	if err := c.doService(ctx, http.MethodPost, serviceAuthorizationAPI, "/bff/org-admin/grants/standing", body, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// GrantFilter narrows the grant list by the list DTO's own filters
// (subjectKind, subjectRef, capability); an empty field is not sent. UpdateGrantDto
// cannot change those three, so a filter from state keeps the match on one short
// page and no row shifts between pages. The environment is not a filter: an
// administrator can move a grant to another environment (UpdateGrantDto.environment),
// and a filter on the old one would report a live grant as gone.
type GrantFilter struct {
	SubjectKind, SubjectRef, Capability string
}

func (f GrantFilter) query(limit, offset int) string {
	q := neturl.Values{}
	for k, v := range map[string]string{
		"subjectKind": f.SubjectKind, "subjectRef": f.SubjectRef,
		"capability": f.Capability,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	q.Set("limit", strconv.Itoa(limit))
	q.Set("offset", strconv.Itoa(offset))
	return "?" + q.Encode()
}

// FindGrant lists the org's live grants (GET /bff/org-admin/grants) narrowed by
// filter and returns the one with id, or nil when there is none or it is revoked.
func (c *Client) FindGrant(ctx context.Context, id string, filter GrantFilter) (*StandingGrant, error) {
	for offset := 0; ; {
		var page []StandingGrant
		q := filter.query(grantListPageSize, offset)
		if err := c.doService(ctx, http.MethodGet, serviceAuthorizationAPI, "/bff/org-admin/grants"+q, nil, &page); err != nil {
			return nil, err
		}
		for i := range page {
			if page[i].ID == id {
				if page[i].RevokedAt != nil {
					return nil, nil
				}
				return &page[i], nil
			}
		}
		if len(page) < grantListPageSize {
			return nil, nil
		}
		offset += len(page)
	}
}

// RevokeGrant revokes a grant (POST /bff/org-admin/grants/:id/revoke,
// orgAdmin.grant.revoke).
func (c *Client) RevokeGrant(ctx context.Context, id string) error {
	return c.doService(ctx, http.MethodPost, serviceAuthorizationAPI, "/bff/org-admin/grants/"+neturl.PathEscape(id)+"/revoke", nil, nil)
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
