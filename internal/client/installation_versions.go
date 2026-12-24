// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	neturl "net/url"
)

// Which version an installation moves to, on Biome Host:
//
//	GET         /org-biome-installations/{id}                    -> the row with `versionControl`
//	PUT, DELETE /biome-lifecycle/installations/{id}/channel      -> choose a release channel, or clear the choice
//	PUT, DELETE /biome-lifecycle/installations/{id}/follow
//	PUT, DELETE /biome-lifecycle/installations/{id}/pin
//	PUT         /biome-lifecycle/installations/{id}/update-mode
//
// The routes under /biome-lifecycle admit only a person's own token, and the row
// states `versionControl` only to such a token.

// CodeNoDeclaredChannel answers a clear of the channel choice when no
// declaration states a channel to go back to.
const CodeNoDeclaredChannel = "BIOME_NO_DECLARED_CHANNEL"

// liveFixPin is the live fix an owed fix stated on a pin stands in for.
const liveFixPin = "pin"

// InstallationFollowing is the `versionControl.follow` of a followed channel.
const InstallationFollowing = "following"

// OwedFix is the root fix a pin owes.
type OwedFix struct {
	Ref    string `json:"ref"`
	Owner  string `json:"owner"`
	Reason string `json:"reason"`
}

// InstallationVersion is the part of an installation row the provider reads.
type InstallationVersion struct {
	OwedFix *OwedFix `json:"owedFix"`
	// VersionControl is nil when the server does not state it: an older Biome
	// Host, or a token that is not a person's own. That is unknown, never a value.
	VersionControl *VersionControl `json:"versionControl"`
}

// VersionControl is the `versionControl` block of an installation row.
type VersionControl struct {
	DeclaredChannel *string `json:"declaredChannel"`
	Follow          string  `json:"follow"`
	Pin             *struct {
		Digest string `json:"digest"`
	} `json:"pin"`
	// UpdateMode is the mode the installation states itself; nil when none.
	UpdateMode *string `json:"updateMode"`
}

// HasAPIBaseURL reports whether the gateway-routed services can be reached.
func (c *Client) HasAPIBaseURL() bool {
	return c.apiBaseURL != ""
}

// ReadInstallationVersion reads the row of an installation of the provider's org.
func (c *Client) ReadInstallationVersion(ctx context.Context, id string) (*InstallationVersion, error) {
	var out InstallationVersion
	if err := c.doService(ctx, http.MethodGet, serviceBiomeHostAPI, "/org-biome-installations/"+neturl.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) doInstallationVersion(ctx context.Context, method, id, choice string, body any) error {
	path := "/biome-lifecycle/installations/" + neturl.PathEscape(id) + "/" + choice
	return c.doService(ctx, method, serviceBiomeHostAPI, path, body, nil)
}

// SetInstallationChannel chooses the release channel the installation follows.
func (c *Client) SetInstallationChannel(ctx context.Context, id, channel string) error {
	return c.doInstallationVersion(ctx, http.MethodPut, id, "channel", map[string]string{"channel": channel})
}

// ClearInstallationChannel clears the choice: the installation goes back to its declared channel.
func (c *Client) ClearInstallationChannel(ctx context.Context, id string) error {
	return c.doInstallationVersion(ctx, http.MethodDelete, id, "channel", nil)
}

// SetInstallationFollow starts or stops following the channel.
func (c *Client) SetInstallationFollow(ctx context.Context, id string, follow bool) error {
	method := http.MethodDelete
	if follow {
		method = http.MethodPut
	}
	return c.doInstallationVersion(ctx, method, id, "follow", nil)
}

// PinInstallation freezes the installation at digest; an empty digest is the
// release that serves. A nil owedFix leaves a stored one as it is.
func (c *Client) PinInstallation(ctx context.Context, id, digest string, owedFix *OwedFix) error {
	body := map[string]any{}
	if digest != "" {
		body["digest"] = digest
	}
	if owedFix != nil {
		body["owedFix"] = map[string]string{"ref": owedFix.Ref, "owner": owedFix.Owner, "reason": owedFix.Reason, "liveFix": liveFixPin}
	}
	return c.doInstallationVersion(ctx, http.MethodPut, id, "pin", body)
}

// UnpinInstallation lifts the pin and the owed fix it stated.
func (c *Client) UnpinInstallation(ctx context.Context, id string) error {
	return c.doInstallationVersion(ctx, http.MethodDelete, id, "pin", nil)
}

// SetInstallationUpdateMode states the update mode of one installation.
func (c *Client) SetInstallationUpdateMode(ctx context.Context, id, mode string) error {
	return c.doInstallationVersion(ctx, http.MethodPut, id, "update-mode", map[string]string{"updateMode": mode})
}
