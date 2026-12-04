// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"net/http"
)

// The installation-binding door of the authorization-api, reached through the
// gateway as `authorization-api`:
//
//	GET  /platform/installation-bindings         -> the live Owner and Admin bindings
//	PUT  /platform/installation-bindings         -> bind (idempotent on the same terms)
//	POST /platform/installation-bindings/unbind  -> end the live binding of a key
const installationBindingsPath = "/platform/installation-bindings"

// The door's refusal codes the provider tells apart.
const (
	// CodeInstallationLastOwner answers an unbind of the last durable Installation Owner.
	CodeInstallationLastOwner = "INSTALLATION_LAST_OWNER"
	// CodeBindingConflict answers a bind of a live key with other terms.
	CodeBindingConflict = "BINDING_CONFLICT"
)

// InstallationBinding is a live installation role binding as the door answers it.
type InstallationBinding struct {
	ID        string  `json:"id"`
	Role      string  `json:"role"`
	Subject   string  `json:"subject"`
	Until     *string `json:"until"`
	CreatedBy string  `json:"createdBy"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
}

// InstallationBindingList is the door's list answer. Unknown members (the
// pending bindings a later release adds) are ignored.
type InstallationBindingList struct {
	Bindings        []InstallationBinding `json:"bindings"`
	ViewerMayDecide bool                  `json:"viewerMayDecide"`
}

// InstallationBindingKey names one binding: a role of a subject.
type InstallationBindingKey struct {
	Role    string
	Subject string
}

// body is the one place the request-body fields that name a binding are shaped.
// A subject that is not yet a user (a person known only by directory identity or
// verified email, bound before first sign-in) goes to the door's separate pending
// routes through an optional `person` block of the resource, not as new fields on
// this body, so existing configurations keep working unchanged.
func (k InstallationBindingKey) body() map[string]any {
	return map[string]any{"role": k.Role, "subject": k.Subject}
}

type installationBindingWrite struct {
	Binding InstallationBinding `json:"binding"`
	Written bool                `json:"written"`
}

type installationBindingEnd struct {
	Binding *InstallationBinding `json:"binding"`
	Ended   bool                 `json:"ended"`
}

// doInstallationService is doService for the installation-scoped door: it sends
// no X-Xema-Org-Id and does not wait for the provider's org.
func (c *Client) doInstallationService(ctx context.Context, method, service, path string, body any, out any) error {
	u, err := c.serviceURL(service, path)
	if err != nil {
		return err
	}
	err = c.doRequest(ctx, method, u, nil, body, out, false)
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		apiErr.Service = service
	}
	return err
}

// ListInstallationBindings lists the live Owner and Admin bindings.
func (c *Client) ListInstallationBindings(ctx context.Context) (*InstallationBindingList, error) {
	var out InstallationBindingList
	if err := c.doInstallationService(ctx, http.MethodGet, serviceAuthorizationAPI, installationBindingsPath, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// BindInstallation binds key, ending at until (RFC 3339; empty for no end). It
// reports whether the door wrote: false is the idempotent answer for a binding
// that already stands with the same terms.
func (c *Client) BindInstallation(ctx context.Context, key InstallationBindingKey, until string) (*InstallationBinding, bool, error) {
	body := key.body()
	if until != "" {
		body["until"] = until
	}
	var out installationBindingWrite
	if err := c.doInstallationService(ctx, http.MethodPut, serviceAuthorizationAPI, installationBindingsPath, body, &out); err != nil {
		return nil, false, err
	}
	return &out.Binding, out.Written, nil
}

// UnbindInstallation ends the live binding of key. The binding is nil and ended
// false when nothing was live.
func (c *Client) UnbindInstallation(ctx context.Context, key InstallationBindingKey) (*InstallationBinding, bool, error) {
	var out installationBindingEnd
	if err := c.doInstallationService(ctx, http.MethodPost, serviceAuthorizationAPI, installationBindingsPath+"/unbind", key.body(), &out); err != nil {
		return nil, false, err
	}
	return out.Binding, out.Ended, nil
}
