// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	neturl "net/url"
)

// CodeProcessNotFound answers a name no process of the organization has.
const CodeProcessNotFound = "COMPOSED_PROCESS_NOT_FOUND"

// ProcessOrgImage is the boot image an organization selected for a process.
type ProcessOrgImage struct {
	RevisionID string `json:"revisionId"`
	ReasonCode string `json:"reasonCode"`
}

func processPath(process string) string {
	return "/biome-lifecycle/processes/" + neturl.PathEscape(process)
}

// ProcessOrgImageOf reads the image selected for a process, nil when none is.
func (c *Client) ProcessOrgImageOf(ctx context.Context, process string) (*ProcessOrgImage, error) {
	var out struct {
		OrgImage *ProcessOrgImage `json:"orgImage"`
	}
	if err := c.doService(ctx, http.MethodGet, serviceBiomeHostAPI, processPath(process), nil, &out); err != nil {
		return nil, err
	}
	return out.OrgImage, nil
}

// SelectProcessOrgImage runs a process from a boot image revision.
func (c *Client) SelectProcessOrgImage(ctx context.Context, process, revisionID, imageClass string) error {
	body := map[string]any{"revisionId": revisionID, "imageClass": imageClass}
	return c.doService(ctx, http.MethodPut, serviceBiomeHostAPI, processPath(process)+"/org-image", body, nil)
}

// RemoveProcessOrgImage returns a process to the deployment's image.
func (c *Client) RemoveProcessOrgImage(ctx context.Context, process string) error {
	return c.doService(ctx, http.MethodDelete, serviceBiomeHostAPI, processPath(process)+"/org-image", nil, nil)
}
