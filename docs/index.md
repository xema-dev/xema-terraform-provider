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
| client_credentials | `client_id` / `XEMA_CLIENT_ID`, `client_secret` / `XEMA_CLIENT_SECRET` (sensitive), `token_endpoint` / `XEMA_TOKEN_ENDPOINT` | A new service token (scope `audience:platform`) is minted before the current one expires, on every request. |

```hcl
provider "xema" {
  endpoint = "https://api.<installation-domain>/api/control-plane-api"
  org      = var.org_id
  # client_id, client_secret and token_endpoint come from XEMA_CLIENT_ID,
  # XEMA_CLIENT_SECRET and XEMA_TOKEN_ENDPOINT in the pipeline.
}
```
