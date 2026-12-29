// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	neturl "net/url"
)

// The runners of a place, reached through the gateway on biome-host-api. A
// client with an org uses the organization's routes, one without an org the
// platform's:
//
//	GET  [/platform]/runtimes/{targetId}/enrollments            -> pages of the runners
//	POST [/platform]/runtimes/{targetId}/enrollments            -> enroll
//	POST [/platform]/runtimes/{targetId}/enrollments/{id}/drain -> stop new work and revoke

// CodeRunnerNameInUse refuses a name a runner that is not revoked holds.
const CodeRunnerNameInUse = "RUNNER_ENROLLMENT_NAME_IN_USE"

// RunnerEnrollment is a runner enrolled on a place. The answer to a create also
// carries a one-time code and its reference: neither is declared here, so they
// are dropped when the answer is read and nothing in the provider can hold them.
//
// The organization's list states no AllowedEnvironmentIDs, MaxTrustTier,
// AllowedLocalities or AllowedKinds; they are then empty.
type RunnerEnrollment struct {
	ID                    string   `json:"id"`
	ExecutionTargetID     string   `json:"executionTargetId"`
	Name                  string   `json:"name"`
	HostName              string   `json:"hostName"`
	DesiredState          string   `json:"desiredState"`
	ObservedState         string   `json:"observedState"`
	ClaimExpired          bool     `json:"claimExpired"`
	AllowedEnvironmentIDs []string `json:"allowedEnvironmentIds"`
	MaxTrustTier          string   `json:"maxTrustTier"`
	AllowedLocalities     []string `json:"allowedLocalities"`
	AllowedKinds          []string `json:"allowedKinds"`
	WorkKinds             []string `json:"workKinds"`
	InFlightPolicy        string   `json:"inFlightPolicy"`
}

// CreateRunnerEnrollment is the body of an enroll.
type CreateRunnerEnrollment struct {
	Name                  string   `json:"name"`
	AllowedEnvironmentIDs []string `json:"allowedEnvironmentIds"`
	MaxTrustTier          string   `json:"maxTrustTier"`
	AllowedLocalities     []string `json:"allowedLocalities"`
	AllowedKinds          []string `json:"allowedKinds"`
	WorkKinds             []string `json:"workKinds"`
	InFlightPolicy        string   `json:"inFlightPolicy"`
}

func (c *Client) runnerEnrollmentsPath(targetID string) string {
	path := "/runtimes/" + neturl.PathEscape(targetID) + "/enrollments"
	if !c.HasOrg() {
		return "/platform" + path
	}
	return path
}

// runnerEnrollmentCall sends one call on the routes of the client's scope.
func (c *Client) runnerEnrollmentCall(ctx context.Context, method, path string, body, out any) error {
	if c.HasOrg() {
		return c.doService(ctx, method, serviceBiomeHostAPI, path, body, out)
	}
	return c.doInstallationService(ctx, method, serviceBiomeHostAPI, path, body, out)
}

// ListRunnerEnrollments lists every runner enrolled on a place, revoked ones included.
func (c *Client) ListRunnerEnrollments(ctx context.Context, targetID string) ([]RunnerEnrollment, error) {
	return listServicePages[RunnerEnrollment](ctx, c, serviceBiomeHostAPI, c.runnerEnrollmentsPath(targetID), c.HasOrg())
}

// CreateRunnerEnrollment enrolls a runner on a place.
func (c *Client) CreateRunnerEnrollment(ctx context.Context, targetID string, body CreateRunnerEnrollment) (*RunnerEnrollment, error) {
	var out RunnerEnrollment
	if err := c.runnerEnrollmentCall(ctx, http.MethodPost, c.runnerEnrollmentsPath(targetID), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DrainRunnerEnrollment stops new work on a runner and begins its revocation.
// Repeating it changes nothing.
func (c *Client) DrainRunnerEnrollment(ctx context.Context, targetID, id string) error {
	path := c.runnerEnrollmentsPath(targetID) + "/" + neturl.PathEscape(id) + "/drain"
	return c.runnerEnrollmentCall(ctx, http.MethodPost, path, nil, nil)
}
