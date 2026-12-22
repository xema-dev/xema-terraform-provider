// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"
	"strings"

	"golang.org/x/oauth2"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// Environment variables that carry the provider's credential, one set per mode.
const (
	envClientID      = "XEMA_CLIENT_ID"
	envClientSecret  = "XEMA_CLIENT_SECRET"
	envTokenEndpoint = "XEMA_TOKEN_ENDPOINT"

	envRefreshToken         = "XEMA_REFRESH_TOKEN"
	envRefreshClientID      = "XEMA_REFRESH_CLIENT_ID"
	envRefreshTokenEndpoint = "XEMA_REFRESH_TOKEN_ENDPOINT"

	envServicePrincipalID = "XEMA_SERVICE_PRINCIPAL_ID"
	envRealm              = "XEMA_REALM"
	envOIDCAudience       = "XEMA_OIDC_AUDIENCE"
)

// authMode is how the provider obtains its bearer. Exactly one applies.
type authMode string

const (
	authModeStaticToken       authMode = "static token"
	authModeClientCredentials authMode = "client_credentials"
	authModeRefreshLogin      authMode = "refresh_token"
	authModeFederated         authMode = "federated"
)

// authInputs is every credential input the provider reads, each already
// resolved from its attribute or environment variable (empty when unset).
type authInputs struct {
	token         string
	clientID      string
	clientSecret  string
	tokenEndpoint string

	refreshToken         string
	refreshClientID      string
	refreshTokenEndpoint string

	servicePrincipalID string
	realm              string
	oidcAudience       string
}

// authInput is one input of a mode: its value and the names an operator sets.
type authInput struct {
	value string
	name  string
}

// authModeSpec is one mode and the complete set of inputs it needs.
type authModeSpec struct {
	mode   authMode
	inputs []authInput
}

func (in authInputs) specs() []authModeSpec {
	return []authModeSpec{
		{authModeStaticToken, []authInput{
			{in.token, "`token` / " + envToken},
		}},
		{authModeClientCredentials, []authInput{
			{in.clientID, "`client_id` / " + envClientID},
			{in.clientSecret, "`client_secret` / " + envClientSecret},
			{in.tokenEndpoint, "`token_endpoint` / " + envTokenEndpoint},
		}},
		{authModeRefreshLogin, []authInput{
			{in.refreshToken, "`refresh_token` / " + envRefreshToken},
			{in.refreshClientID, "`refresh_client_id` / " + envRefreshClientID},
			{in.refreshTokenEndpoint, "`refresh_token_endpoint` / " + envRefreshTokenEndpoint},
		}},
		{authModeFederated, []authInput{
			{in.servicePrincipalID, "`service_principal_id` / " + envServicePrincipalID},
			{in.realm, "`realm` / " + envRealm},
			{in.oidcAudience, "`oidc_audience` / " + envOIDCAudience},
		}},
	}
}

// selectAuthMode returns the one mode whose inputs are all set. No mode, a
// mode with only some of its inputs, or several modes is a configuration
// error naming the variables, never a guess.
func selectAuthMode(in authInputs) (authMode, error) {
	var complete []authModeSpec
	for _, spec := range in.specs() {
		var set, missing []string
		for _, input := range spec.inputs {
			if input.value != "" {
				set = append(set, input.name)
			} else {
				missing = append(missing, input.name)
			}
		}
		switch {
		case len(missing) == 0:
			complete = append(complete, spec)
		case len(set) > 0:
			return "", fmt.Errorf("incomplete %s credentials: set %s as well", spec.mode, strings.Join(missing, ", "))
		}
	}
	switch len(complete) {
	case 0:
		return "", fmt.Errorf("no credential: set exactly one of %s", describeModes(in.specs()))
	case 1:
		return complete[0].mode, nil
	}
	names := make([]string, len(complete))
	for i, spec := range complete {
		names[i] = string(spec.mode)
	}
	return "", fmt.Errorf("several credentials are set (%s): set exactly one of %s", strings.Join(names, ", "), describeModes(in.specs()))
}

func describeModes(specs []authModeSpec) string {
	parts := make([]string, len(specs))
	for i, spec := range specs {
		names := make([]string, len(spec.inputs))
		for j, input := range spec.inputs {
			names[j] = input.name
		}
		parts[i] = string(spec.mode) + " (" + strings.Join(names, ", ") + ")"
	}
	return strings.Join(parts, "; ")
}

// tokenSource builds the bearer source of the selected mode. A static token is
// handled by the client itself and yields a nil source. A federated source
// reaches identity-api through the gateway at apiBaseURL and reads the CI
// platform's OIDC token from getenv.
func (in authInputs) tokenSource(mode authMode, apiBaseURL string, getenv func(string) string) (oauth2.TokenSource, error) {
	switch mode {
	case authModeClientCredentials:
		return client.NewClientCredentialsSource(client.ClientCredentialsConfig{
			ClientID:      in.clientID,
			ClientSecret:  in.clientSecret,
			TokenEndpoint: in.tokenEndpoint,
		}, nil)
	case authModeRefreshLogin:
		return client.NewRefreshLoginSource(client.RefreshLoginConfig{
			ClientID:      in.refreshClientID,
			RefreshToken:  in.refreshToken,
			TokenEndpoint: in.refreshTokenEndpoint,
		}, nil)
	case authModeFederated:
		if apiBaseURL == "" {
			return nil, fmt.Errorf("federated credentials reach identity-api through the gateway: set `api_base_url` / %s", envAPIBaseURL)
		}
		assertions, err := client.AssertionSourceFromEnv(getenv, in.oidcAudience, nil)
		if err != nil {
			return nil, err
		}
		return client.NewFederatedSource(client.FederationConfig{
			APIBaseURL:  apiBaseURL,
			Realm:       in.realm,
			PrincipalID: in.servicePrincipalID,
			Assertions:  assertions,
		}, nil)
	default:
		return nil, nil
	}
}
