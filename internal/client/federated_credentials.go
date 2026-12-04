// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	neturl "net/url"
)

// The federated-credential sub-resource of a service principal on the control plane:
//
//	POST   /control-plane/resources/service-principal/:id/federated-credentials
//	GET    /control-plane/resources/service-principal/:id/federated-credentials/:credentialId
//	DELETE /control-plane/resources/service-principal/:id/federated-credentials/:credentialId
//
// A refusal is an APIError whose Code is one of FEDERATED_ISSUER_NOT_TRUSTED,
// FEDERATED_SUBJECT_NOT_EXACT, FEDERATED_SUBJECT_ALREADY_BOUND,
// FEDERATED_CREDENTIAL_LIMIT, FEDERATED_AUDIENCE_NOT_ALLOWED, FEDERATED_CLAIMS_INSUFFICIENT, PRINCIPAL_NOT_FEDERATED, PRINCIPAL_IS_FEDERATED or RESOURCE_NOT_FOUND; its
// message carries the code and the problem detail.
const federatedCredentialsSegment = "/federated-credentials"

// FederatedCredential is a federated credential of a service principal: the exact
// issuer and subject a pipeline presents. It holds no secret.
type FederatedCredential struct {
	ID          string `json:"id"`
	PrincipalID string `json:"principalId"`
	Issuer      string `json:"issuer"`
	Subject     string `json:"subject"`
	// Audience is the audience the assertion must carry, as the credential states it.
	Audience string `json:"audience"`
	// Claims are the exact claims the assertion must carry besides issuer and subject.
	Claims      map[string]string `json:"claims"`
	Description *string           `json:"description"`
	CreatedAt   string            `json:"createdAt"`
}

// FederatedCredentialInput is the body that binds a federated credential.
type FederatedCredentialInput struct {
	Issuer      string            `json:"issuer"`
	Subject     string            `json:"subject"`
	Audience    string            `json:"audience"`
	Claims      map[string]string `json:"claims"`
	Description string            `json:"description,omitempty"`
}

func (c *Client) federatedCredentialURL(principalID, credentialID string) string {
	u := c.url("service-principal", principalID) + federatedCredentialsSegment
	if credentialID == "" {
		return u
	}
	return u + "/" + neturl.PathEscape(credentialID)
}

// CreateFederatedCredential binds an issuer and subject to a service principal.
// The idempotency key makes a retried request answer the same credential.
func (c *Client) CreateFederatedCredential(ctx context.Context, principalID string, in FederatedCredentialInput, idempotencyKey string) (*FederatedCredential, error) {
	var out FederatedCredential
	headers := map[string]string{"Idempotency-Key": idempotencyKey}
	if err := c.doURLWithHeaders(ctx, http.MethodPost, c.federatedCredentialURL(principalID, ""), headers, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReadFederatedCredential fetches one credential. A withdrawn credential, or a
// principal that is gone, is a 404 (see IsNotFound).
func (c *Client) ReadFederatedCredential(ctx context.Context, principalID, credentialID string) (*FederatedCredential, error) {
	var out FederatedCredential
	if err := c.doURL(ctx, http.MethodGet, c.federatedCredentialURL(principalID, credentialID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteFederatedCredential withdraws a credential: the next exchange under it
// is refused.
func (c *Client) DeleteFederatedCredential(ctx context.Context, principalID, credentialID string) error {
	return c.doURL(ctx, http.MethodDelete, c.federatedCredentialURL(principalID, credentialID), nil, nil)
}
