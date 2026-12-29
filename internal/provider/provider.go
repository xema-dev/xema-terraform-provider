// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

// Package provider implements the Xema Terraform provider on the
// terraform-plugin-framework. It exposes the control-plane-api's wired managed
// resource kinds (project, provider, model-resolution-rule) as Terraform
// resources.
package provider

import (
	"context"
	"net/url"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/xema-dev/xema-terraform-provider/internal/client"
)

// Environment variables used as fallbacks for the provider configuration.
const (
	envEndpoint   = "XEMA_ENDPOINT"
	envOrg        = "XEMA_ORG"
	envToken      = "XEMA_TOKEN"
	envAPIBaseURL = "XEMA_API_BASE_URL"
)

// Ensure xemaProvider satisfies the framework interface.
var _ provider.Provider = (*xemaProvider)(nil)

// xemaProvider is the provider implementation.
type xemaProvider struct {
	version string
}

// New returns a provider factory bound to a build version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &xemaProvider{version: version}
	}
}

// providerModel maps the provider configuration block.
type providerModel struct {
	Endpoint types.String `tfsdk:"endpoint"`
	Org      types.String `tfsdk:"org"`
	Token    types.String `tfsdk:"token"`

	ClientID      types.String `tfsdk:"client_id"`
	ClientSecret  types.String `tfsdk:"client_secret"`
	TokenEndpoint types.String `tfsdk:"token_endpoint"`

	RefreshToken         types.String `tfsdk:"refresh_token"`
	RefreshClientID      types.String `tfsdk:"refresh_client_id"`
	RefreshTokenEndpoint types.String `tfsdk:"refresh_token_endpoint"`

	ServicePrincipalID types.String `tfsdk:"service_principal_id"`
	Realm              types.String `tfsdk:"realm"`
	OIDCAudience       types.String `tfsdk:"oidc_audience"`
	APIBaseURL         types.String `tfsdk:"api_base_url"`
}

func (p *xemaProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "xema"
	resp.Version = p.version
}

func (p *xemaProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Provision Xema platform resources as code through the Xema control-plane-api. " +
			"Authenticate in exactly one way, each by its complete set of inputs (attribute or environment variable); " +
			"none, a partial set or several is a configuration error: " +
			"(1) a static bearer: `token` / XEMA_TOKEN; " +
			"(2) refresh_token (a person's login): `refresh_token` / XEMA_REFRESH_TOKEN, `refresh_client_id` / XEMA_REFRESH_CLIENT_ID and `refresh_token_endpoint` / XEMA_REFRESH_TOKEN_ENDPOINT, which exchanges the refresh token for an access token and again before it expires; " +
			"(2b) client_credentials: `client_id` / XEMA_CLIENT_ID, `client_secret` / XEMA_CLIENT_SECRET and `token_endpoint` / XEMA_TOKEN_ENDPOINT, " +
			"which mints a service token with scope `audience:platform` and mints a new one before it expires, so a long apply never outlives its credential; " +
			"(3) federated, with no stored secret: `service_principal_id` / XEMA_SERVICE_PRINCIPAL_ID, `realm` / XEMA_REALM and `oidc_audience` / XEMA_OIDC_AUDIENCE, " +
			"which exchanges the CI platform's OIDC token (GitHub Actions with `permissions: id-token: write`, or a file named by XEMA_OIDC_TOKEN_FILE) " +
			"at identity-api through `api_base_url` for a service token, and exchanges a fresh OIDC token before it expires.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				Optional:    true,
				Description: "Base URL of the Xema control-plane-api, which should be https; a plain http URL outside loopback sends the token unencrypted and the next major version refuses it. May also be set via the XEMA_ENDPOINT environment variable.",
			},
			"org": schema.StringAttribute{
				Optional: true,
				Description: "Xema organization id. May also be set via the XEMA_ORG environment variable. " +
					"Omit it to run in operator mode: only installation-scoped resources (`xema_org`) work, " +
					"and every org-scoped resource or data source fails with a diagnostic.",
			},
			"api_base_url": schema.StringAttribute{
				Optional: true,
				Description: "Gateway base URL, the same the `xema` CLI uses: a service is reached at `<api_base_url>/<service-name><path>`. " +
					"Needed by the resources and data sources that reach their service through the gateway. " +
					"It should be https; a plain http URL outside loopback sends the token unencrypted and the next major version refuses it. May also be set via the XEMA_API_BASE_URL environment variable.",
			},
			"token": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "Static bearer token: org-admin with `org` set, platform-admin in operator mode. It expires and is never renewed: use refresh_token (a person) or client_credentials (a service principal) for a long run. May also be set via the XEMA_TOKEN environment variable.",
			},
			"client_id": schema.StringAttribute{
				Optional:    true,
				Description: "client_credentials mode: the service principal's client id. May also be set via the XEMA_CLIENT_ID environment variable.",
			},
			"client_secret": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "client_credentials mode: the service principal's client secret. May also be set via the XEMA_CLIENT_SECRET environment variable.",
			},
			"refresh_token": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "refresh_token mode (a person's login): the refresh token the realm client issued to `xema login`. The provider exchanges it for an access token and exchanges again before that token expires, so a long apply outlives it; a refused exchange fails with an error asking for a new login. May also be set via the XEMA_REFRESH_TOKEN environment variable.",
			},
			"refresh_client_id": schema.StringAttribute{
				Optional:    true,
				Description: "refresh_token mode: the realm's public client the refresh token was issued to. May also be set via the XEMA_REFRESH_CLIENT_ID environment variable.",
			},
			"refresh_token_endpoint": schema.StringAttribute{
				Optional:    true,
				Description: "refresh_token mode: the OAuth token endpoint the refresh token is exchanged at. May also be set via the XEMA_REFRESH_TOKEN_ENDPOINT environment variable.",
			},
			"service_principal_id": schema.StringAttribute{
				Optional:    true,
				Description: "federated mode: the id of the federated service principal the pipeline acts as. May also be set via the XEMA_SERVICE_PRINCIPAL_ID environment variable.",
			},
			"realm": schema.StringAttribute{
				Optional:    true,
				Description: "federated mode: the realm that declares the CI platform as a trusted OIDC issuer. May also be set via the XEMA_REALM environment variable.",
			},
			"oidc_audience": schema.StringAttribute{
				Optional:    true,
				Description: "federated mode: the audience the realm declares for the CI issuer, requested for the OIDC token. May also be set via the XEMA_OIDC_AUDIENCE environment variable.",
			},
			"token_endpoint": schema.StringAttribute{
				Optional:    true,
				Description: "client_credentials mode: the OAuth token endpoint the client id and secret are exchanged at. May also be set via the XEMA_TOKEN_ENDPOINT environment variable.",
			},
		},
	}
}

func (p *xemaProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	endpoint := resolve(cfg.Endpoint, envEndpoint)
	orgPending := cfg.Org.IsUnknown()
	org := ""
	if !orgPending {
		org = resolve(cfg.Org, envOrg)
	}
	auth := authInputs{
		token:         resolve(cfg.Token, envToken),
		clientID:      resolve(cfg.ClientID, envClientID),
		clientSecret:  resolve(cfg.ClientSecret, envClientSecret),
		tokenEndpoint: resolve(cfg.TokenEndpoint, envTokenEndpoint),

		refreshToken:         resolve(cfg.RefreshToken, envRefreshToken),
		refreshClientID:      resolve(cfg.RefreshClientID, envRefreshClientID),
		refreshTokenEndpoint: resolve(cfg.RefreshTokenEndpoint, envRefreshTokenEndpoint),

		servicePrincipalID: resolve(cfg.ServicePrincipalID, envServicePrincipalID),
		realm:              resolve(cfg.Realm, envRealm),
		oidcAudience:       resolve(cfg.OIDCAudience, envOIDCAudience),
	}

	if endpoint == "" {
		resp.Diagnostics.AddAttributeError(pathOf("endpoint"),
			"Missing control-plane endpoint",
			"Set the `endpoint` provider attribute or the XEMA_ENDPOINT environment variable.")
	}
	apiBaseURL := resolve(cfg.APIBaseURL, envAPIBaseURL)
	mode, modeErr := selectAuthMode(auth)
	// Both carry the bearer token. A plain http one still works in this major
	// version, except the api_base_url a federated login sends its CI token to;
	// a redirect from https to plain http is refused by the client.
	for _, u := range []struct{ name, value string }{{"endpoint", endpoint}, {"api_base_url", apiBaseURL}} {
		if u.name == "api_base_url" && mode == authModeFederated {
			continue
		}
		if parsed, err := url.Parse(u.value); err != nil || parsed.Scheme != "http" || parsed.Host == "" {
			continue
		}
		if err := client.RequireHTTPS(u.name, u.value); err != nil {
			resp.Diagnostics.AddAttributeWarning(pathOf(u.name), "The token travels unencrypted",
				err.Error()+". This version still accepts it; the next major version refuses it.")
		}
	}
	if modeErr != nil {
		resp.Diagnostics.AddError("Invalid provider credentials", modeErr.Error())
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// No org (configured or via XEMA_ORG) is operator mode, never a default org.
	// An org that is unknown at plan (fed from another resource) is deferred to
	// apply, where it is known.
	var c *client.Client
	if orgPending {
		c = client.NewOrgPending(endpoint, auth.token, nil)
	} else {
		c = client.New(endpoint, org, auth.token, nil)
	}
	tokens, err := auth.tokenSource(mode, apiBaseURL, os.Getenv)
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider credentials", err.Error())
		return
	}
	if tokens != nil {
		c.WithTokenSource(tokens)
	}
	c.WithAPIBaseURL(apiBaseURL)
	resp.DataSourceData = c
	resp.ResourceData = c
}

func (p *xemaProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewProjectResource,
		NewProviderResource,
		NewModelResolutionRuleResource,
		NewModelStrategyResource,
		NewOrgModelDefaultResource,
		NewDirectoryBindingResource,
		NewPublicExposureResource,
		NewOrgSettingResource,
		NewCredentialBindingResource,
		NewConnectorCredentialBindingResource,
		NewCredentialDefaultResource,
		NewEgressDestinationsResource,
		NewConnectionResource,
		NewRoleResource,
		NewAuthorizationBindingResource,
		NewAuthorizationRelationshipResource,
		NewGuardrailResource,
		NewOrgResource,
		NewDeliverableSpecResource,
		NewBiomeInstallResource,
		NewPortalResource,
		NewAgentResource,
		NewServicePrincipalResource,
		NewFederatedCredentialResource,
		NewTeamResource,
		NewEnvironmentResource,
		NewSkillResource,
		NewModelResource,
		NewSpaceResource,
		NewInstallationBindingResource,
		NewServiceConsentResource,
		NewExecutionTargetResource,
		NewRunnerEnrollmentResource,
		NewOrgRuntimeImageResource,
		NewOrgRuntimeBootImageResource,
		NewProcessOrgImageResource,
	}
}

func (p *xemaProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewProjectDataSource,
		NewProviderDataSource,
		NewModelDataSource,
		NewModelResolutionRuleDataSource,
		NewModelStrategyDataSource,
		NewOrgModelDefaultDataSource,
		NewDirectoryBindingDataSource,
		NewPublicExposureDataSource,
		NewOrgSettingDataSource,
		NewCredentialBindingDataSource,
		NewCredentialDefaultDataSource,
		NewEgressDestinationsDataSource,
		NewConnectionDataSource,
		NewConnectorCredentialBindingDataSource,
		NewAgentDataSource,
		NewSkillDataSource,
		NewRoleDataSource,
		NewAuthorizationBindingDataSource,
		NewAuthorizationRelationshipDataSource,
		NewGuardrailDataSource,
		NewServicePrincipalDataSource,
		NewTeamDataSource,
		NewEnvironmentDataSource,
		NewSpaceDataSource,
		NewOrgDataSource,
		NewDeliverableSpecDataSource,
		NewBiomeInstallDataSource,
		NewExecutionTargetDataSource,
		NewWorkspaceImageVariantDataSource,
		NewPortalDataSource,
	}
}

// resolve returns the configured value if known and non-empty, else the env var.
func resolve(v types.String, env string) string {
	if !v.IsNull() && !v.IsUnknown() && v.ValueString() != "" {
		return v.ValueString()
	}
	return os.Getenv(env)
}
