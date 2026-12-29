// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
)

// An organization's own runtime images of workspace-orchestrator-api:
//
//	GET  /org-runtime-images                        -> the identities
//	POST /org-runtime-images                        -> register a worker image and release it
//	GET  /org-runtime-images/{id}/revisions         -> its revisions
//	GET  /org-runtime-images/{id}/history           -> its releases
//	POST /org-runtime-images/{id}/retire            -> retire it
//	POST /org-runtime-images/boot-revisions         -> register a variant's build as a boot image
//	POST /org-runtime-images/{id}/revisions/{revisionId}/withdraw
const orgRuntimeImagesPath = "/org-runtime-images"

// The purposes of an image identity.
const (
	RuntimeImagePurposeWorker      = "worker_runtime"
	RuntimeImagePurposeProcessBoot = "process_boot"
)

// RuntimeImageIdentity is an image of the organization.
type RuntimeImageIdentity struct {
	ResourceID string `json:"resourceId"`
	Slug       string `json:"slug"`
	Purpose    string `json:"purpose"`
}

// RuntimeImageBootFacts is what a boot image revision states beside a worker one.
type RuntimeImageBootFacts struct {
	BootImageClass string  `json:"bootImageClass"`
	WithdrawnAt    *string `json:"withdrawnAt"`
}

// RuntimeImageRevision is one revision of an image.
type RuntimeImageRevision struct {
	RevisionID                       string                 `json:"revisionId"`
	ResourceID                       string                 `json:"resourceId"`
	Repository                       string                 `json:"repository"`
	Digest                           string                 `json:"digest"`
	RegistryCredentialBindingID      *string                `json:"registryCredentialBindingId"`
	AcknowledgedRelinquishedControls []string               `json:"acknowledgedRelinquishedControls"`
	Boot                             *RuntimeImageBootFacts `json:"boot"`
}

// RuntimeImageRelease is one entry of an image's release history.
type RuntimeImageRelease struct {
	ReleaseSetID   string `json:"releaseSetId"`
	RevisionID     string `json:"revisionId"`
	ChannelVersion int64  `json:"channelVersion"`
	Retired        bool   `json:"retired"`
}

// RegisterRuntimeImage is the body of a worker image registration.
type RegisterRuntimeImage struct {
	Slug                             string   `json:"slug"`
	Repository                       string   `json:"repository"`
	Digest                           string   `json:"digest"`
	RegistryCredentialBindingID      string   `json:"registryCredentialBindingId,omitempty"`
	AcknowledgedRelinquishedControls []string `json:"acknowledgedRelinquishedControls"`
	IdempotencyKey                   string   `json:"idempotencyKey"`
}

// RuntimeImageReleased is the outcome of a registration that took effect.
const RuntimeImageReleased = "promoted"

// RegisteredRuntimeImage answers a registration; Settlement says whether the
// revision became the stable one.
type RegisteredRuntimeImage struct {
	Identity   RuntimeImageIdentity `json:"identity"`
	Revision   RuntimeImageRevision `json:"revision"`
	Reused     bool                 `json:"reused"`
	Settlement struct {
		Outcome   string  `json:"outcome"`
		LastError *string `json:"lastError"`
	} `json:"settlement"`
}

func runtimeImagePath(id string) string {
	return orgRuntimeImagesPath + "/" + neturl.PathEscape(id)
}

func (c *Client) imageCall(ctx context.Context, method, path string, body, out any) error {
	return c.doService(ctx, method, serviceWorkspaceOrchestratorAPI, path, body, out)
}

// ListRuntimeImages lists the organization's images.
func (c *Client) ListRuntimeImages(ctx context.Context) ([]RuntimeImageIdentity, error) {
	var out []RuntimeImageIdentity
	err := c.imageCall(ctx, http.MethodGet, orgRuntimeImagesPath, nil, &out)
	return out, err
}

// ListRuntimeImageRevisions lists the revisions of an image.
func (c *Client) ListRuntimeImageRevisions(ctx context.Context, id string) ([]RuntimeImageRevision, error) {
	var out []RuntimeImageRevision
	err := c.imageCall(ctx, http.MethodGet, runtimeImagePath(id)+"/revisions", nil, &out)
	return out, err
}

// ListRuntimeImageReleases lists the release history of an image.
func (c *Client) ListRuntimeImageReleases(ctx context.Context, id string) ([]RuntimeImageRelease, error) {
	var out []RuntimeImageRelease
	err := c.imageCall(ctx, http.MethodGet, runtimeImagePath(id)+"/history", nil, &out)
	return out, err
}

// RegisterRuntimeImage registers a worker image and releases it as stable.
func (c *Client) RegisterRuntimeImage(ctx context.Context, body RegisterRuntimeImage) (*RegisteredRuntimeImage, error) {
	var out RegisteredRuntimeImage
	if err := c.imageCall(ctx, http.MethodPost, orgRuntimeImagesPath, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RetireRuntimeImage retires a worker image.
func (c *Client) RetireRuntimeImage(ctx context.Context, id string) error {
	return c.imageCall(ctx, http.MethodPost, runtimeImagePath(id)+"/retire", map[string]any{}, nil)
}

// RegisterRuntimeBootImage registers the build of a variant made at builtAt.
func (c *Client) RegisterRuntimeBootImage(ctx context.Context, variantSlug, builtAt string) (*RegisteredRuntimeImage, error) {
	var out RegisteredRuntimeImage
	body := map[string]any{"variantSlug": variantSlug, "builtAt": builtAt}
	if err := c.imageCall(ctx, http.MethodPost, orgRuntimeImagesPath+"/boot-revisions", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WithdrawRuntimeBootImage withdraws a boot image revision. A process running
// it keeps running.
func (c *Client) WithdrawRuntimeBootImage(ctx context.Context, id, revisionID string) error {
	path := runtimeImagePath(id) + "/revisions/" + neturl.PathEscape(revisionID) + "/withdraw"
	return c.imageCall(ctx, http.MethodPost, path, nil, nil)
}

// WorkspaceImageVariant is a variant of the organization in container-registry-api.
type WorkspaceImageVariant struct {
	ID             string  `json:"id"`
	Slug           string  `json:"slug"`
	Status         string  `json:"status"`
	BootImageClass *string `json:"bootImageClass"`
	RegistryRef    *string `json:"registryRef"`
	BuiltAt        *string `json:"builtAt"`
}

// ListWorkspaceImageVariants lists the organization's variants. The service
// answers {"variants": [...]} with no envelope; a body without that member is an
// error, so that it does not pass for an organization with no variant.
func (c *Client) ListWorkspaceImageVariants(ctx context.Context) ([]WorkspaceImageVariant, error) {
	var out struct {
		Variants *[]WorkspaceImageVariant `json:"variants"`
	}
	if err := c.getBareService(ctx, serviceContainerRegistryAPI, "/workspace-image-variants", &out); err != nil {
		return nil, err
	}
	if out.Variants == nil {
		return nil, fmt.Errorf("decode response: %s answered without `variants`", serviceContainerRegistryAPI)
	}
	return *out.Variants, nil
}
