# Xema Provider

Provision Xema platform resources as code through the Xema control-plane-api. See the
[README](../README.md) for the endpoint, org and operator mode.

## Authentication

Authenticate in exactly one way, each by its complete set of inputs (provider attribute or
environment variable). No mode, a partial set or several modes is a configuration error that
names the variables.

| Mode | Inputs | Renewal |
| ---- | ------ | ------- |
| Static token | `token` / `XEMA_TOKEN` | None: the token expires. |
| refresh_token (a person's login) | `refresh_token` / `XEMA_REFRESH_TOKEN` (sensitive), `refresh_client_id` / `XEMA_REFRESH_CLIENT_ID`, `refresh_token_endpoint` / `XEMA_REFRESH_TOKEN_ENDPOINT` | The refresh token is exchanged for an access token, and exchanged again before that token expires, on every request. A refused exchange fails with an error asking for a new login. |
| client_credentials | `client_id` / `XEMA_CLIENT_ID`, `client_secret` / `XEMA_CLIENT_SECRET` (sensitive), `token_endpoint` / `XEMA_TOKEN_ENDPOINT` | A new service token (scope `audience:platform`) is minted before the current one expires, on every request. |
| Federated | `service_principal_id` / `XEMA_SERVICE_PRINCIPAL_ID`, `realm` / `XEMA_REALM`, `oidc_audience` / `XEMA_OIDC_AUDIENCE`, and `api_base_url` / `XEMA_API_BASE_URL` | The CI platform's OIDC token is exchanged at identity-api for a 15-minute service token; a fresh OIDC token is exchanged before it expires. No secret is stored. |

### Federated assertion sources

The OIDC token comes from, in order: GitHub Actions (`ACTIONS_ID_TOKEN_REQUEST_URL` and
`ACTIONS_ID_TOKEN_REQUEST_TOKEN`, present when the job has `permissions: id-token: write`; the
token is requested for `oidc_audience`), then the file named by `XEMA_OIDC_TOKEN_FILE`, read again
on every exchange. A refusal is `400 invalid_grant`: the principal's `xema_federated_credential`
(issuer, subject, audience, pinned claims) does not match the token, or the realm does not declare
the issuer for that audience.

```hcl
provider "xema" {
  endpoint = "https://api.<installation-domain>/api/control-plane-api"
  org      = var.org_id
  # client_id, client_secret and token_endpoint come from XEMA_CLIENT_ID,
  # XEMA_CLIENT_SECRET and XEMA_TOKEN_ENDPOINT in the pipeline.
}
```
