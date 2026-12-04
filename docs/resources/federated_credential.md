# xema_federated_credential (Resource)

A federated credential binds one exact CI issuer and subject to a service principal created with
`authentication = "federated"`, so the pipeline acts as the principal with **no stored secret**. The pipeline presents
its platform's OIDC token; Xema checks the issuer, the exact subject and the audience.

## Authority and trust

- The credential running Terraform must be an organization administrator's own token; a service token is refused.
- The issuer must be trusted in the realm's deployment configuration. Any other issuer is refused with
  `FEDERATED_ISSUER_NOT_TRUSTED`.
- The audience a token must carry is the realm's. It is reported in the computed `audience` attribute.
- The subject is matched byte for byte. A wildcard, glob or blank subject is refused with
  `FEDERATED_SUBJECT_NOT_EXACT`; the provider also refuses one at plan time (`*`, `?`, `[`, `]`, `{`, `}`, control
  characters, leading or trailing whitespace).
- Binding an issuer and subject that a live credential already holds is refused with
  `FEDERATED_SUBJECT_ALREADY_BOUND`; a principal holds a bounded number of live credentials
  (`FEDERATED_CREDENTIAL_LIMIT`). A federated principal has no secret, so rotating it is refused
  (`PRINCIPAL_IS_FEDERATED`); the provider refuses the rotation settings at plan time.
- The credential holds no secret, so nothing sensitive enters state.

## Example

```terraform
resource "xema_service_principal" "deploy" {
  name           = "deploy"
  display_name   = "Deploy pipeline"
  authentication = "federated"
}

resource "xema_federated_credential" "github_prod" {
  service_principal_id = xema_service_principal.deploy.id
  issuer               = "https://token.actions.githubusercontent.com"
  subject              = "repo:acme/billing:environment:prod"
}
```

For an Entra managed identity, use `issuer = "https://login.microsoftonline.com/<tenant>/v2.0"` and the identity's
object id as `subject`.

## Schema

### Required

- `service_principal_id` (String) The federated principal the credential acts as. A change replaces the credential.
- `issuer` (String) The exact `iss`, starting with `https://`. A change replaces the credential.
- `subject` (String) The exact `sub`. A change replaces the credential.

### Optional

- `description` (String) What it is for, at most 500 characters. A change replaces the credential.

### Read-Only

- `id` (String) The credential id.
- `audience` (String) The audience the token must carry; null when the realm no longer declares the issuer.
- `created_at` (String) When the credential was bound.

## Import

```shell
terraform import xema_federated_credential.github_prod <service_principal_id>/<credential_id>
```

## Notes

- **Drift.** A credential withdrawn outside Terraform reads as removed, and the next plan binds it again.
- Destroy withdraws the credential: the next exchange under it is refused. One already gone is a successful destroy.
