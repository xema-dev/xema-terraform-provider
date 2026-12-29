// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	neturl "net/url"
)

// The places to run (execution targets) of biome-host-api, reached through the
// gateway:
//
//	GET   /execution-targets               -> pages of the places the org sees
//	POST  /execution-targets               -> create
//	PATCH /execution-targets/{slug}        -> change
//	POST  /execution-targets/{slug}/retire -> take a place nothing uses out of service
const executionTargetsPath = "/execution-targets"

// The refusal codes of the places routes the provider tells apart.
const (
	CodeExecutionTargetExists = "EXECUTION_TARGET_ALREADY_EXISTS"
	CodeExecutionTargetInUse  = "EXECUTION_TARGET_IN_USE"
)

// ExecutionTarget is a place to run as the service answers it.
type ExecutionTarget struct {
	ID                    string            `json:"id"`
	Slug                  string            `json:"slug"`
	DisplayName           string            `json:"displayName"`
	OwnerSpaceKind        string            `json:"ownerSpaceKind"`
	Isolation             string            `json:"isolation"`
	Locality              string            `json:"locality"`
	MinTrustTier          string            `json:"minTrustTier"`
	MaxTrustTier          string            `json:"maxTrustTier"`
	AllowedLocalities     []string          `json:"allowedLocalities"`
	Labels                map[string]string `json:"labels"`
	MaxDataClassification *string           `json:"maxDataClassification"`
	Status                string            `json:"status"`
	IsDefault             bool              `json:"isDefault"`
	OperatorKind          string            `json:"operatorKind"`
	CredentialDelivery    string            `json:"credentialDelivery"`
}

// ResourceUse is one thing a refusal to retire names as still using a resource.
type ResourceUse struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

// ListExecutionTargets lists every place the org sees.
func (c *Client) ListExecutionTargets(ctx context.Context) ([]ExecutionTarget, error) {
	return listServicePages[ExecutionTarget](ctx, c, serviceBiomeHostAPI, executionTargetsPath, true)
}

// CreateExecutionTarget creates a place from body.
func (c *Client) CreateExecutionTarget(ctx context.Context, body map[string]any) (*ExecutionTarget, error) {
	var out ExecutionTarget
	if err := c.doService(ctx, http.MethodPost, serviceBiomeHostAPI, executionTargetsPath, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateExecutionTarget changes the fields named in body; the others stay.
func (c *Client) UpdateExecutionTarget(ctx context.Context, slug string, body map[string]any) (*ExecutionTarget, error) {
	var out ExecutionTarget
	path := executionTargetsPath + "/" + neturl.PathEscape(slug)
	if err := c.doService(ctx, http.MethodPatch, serviceBiomeHostAPI, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RetireExecutionTarget takes a place out of service. The service refuses with
// CodeExecutionTargetInUse, and changes nothing, while anything uses it.
func (c *Client) RetireExecutionTarget(ctx context.Context, slug string) error {
	path := executionTargetsPath + "/" + neturl.PathEscape(slug) + "/retire"
	return c.doService(ctx, http.MethodPost, serviceBiomeHostAPI, path, nil, nil)
}
