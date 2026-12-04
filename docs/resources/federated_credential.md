# xema_federated_credential (Resource)

A federated credential binds one exact CI issuer and subject to a service principal created with
`authentication = "federated"`, so the pipeline acts as the principal with **no stored secret**. The pipeline presents
its platform's OIDC token; Xema checks the issuer, the exact subject and the audience.

## Authority and trust

- The credential running Terraform must be an organization administrator's own token; a service token is refused.
- The issuer must be trusted in the realm's deployment configuration. Any other issuer is refused with
  `FEDERATED_ISSUER_NOT_TRUSTED`.
- The audience is per issuer and an exact match: the value the realm declares for this issuer, with no suffix and no normalisation. The service refuses any other (`FEDERATED_AUDIENCE_NOT_ALLOWED`). The pipeline requests its OIDC token for that same audience.
- **GitHub Actions.** The workflow needs `permissions: id-token: write` and must request the token for the credential's audience: `core.getIDToken('<audience>')`, or `curl -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=<audience>"`. GitHub's default audience (`https://github.com/<owner>`) is refused. The token exchange (`POST /service-principal-federation/token` with `{realm, principalId, assertion}`) names the principal, so the pipeline must pass the principal's id: this resource's `service_principal_id`, that is the `id` of the `xema_service_principal`.
- **Entra managed identity.** A v2 managed-identity token carries the declared app id as `aud`, so the audience is the value Entra puts in `aud` (the application ID URI or the client id GUID), as the admin configured it.
- `claims` pin the caller beyond the subject (GitHub Actions: `repository_id` and `repository_owner_id`; Entra: `oid`). Too few to identify the caller is refused (`FEDERATED_CLAIMS_INSUFFICIENT`). A principal that is not federated refuses credentials (`PRINCIPAL_NOT_FEDERATED`).
- The subject is matched byte for byte. A wildcard, glob or blank subject is refused with
  `FEDERATED_SUBJECT_NOT_EXACT`; the provider also refuses one at plan time (`*`, `?`, `[`, `]`, `{`, `}`, control
  characters, leading or trailing whitespace).
- Binding an issuer, subject and audience that a live credential already holds is refused with
  `FEDERATED_SUBJECT_ALREADY_BOUND`; this principal already has a credential for that issuer, subject and audience, so withdraw the existing credential. Credentials are unique per principal only: another organization declaring the same repository is admitted and never blocks you; a principal holds a bounded number of live credentials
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
  audience             = "xema-store-publish"
  claims = {
    repository_id       = "123456789"
    repository_owner_id = "987654321"
  }
}
```

For an Entra managed identity, use `issuer = "https://login.microsoftonline.com/<tenant>/v2.0"`, the identity's
object id as `subject` and `claims = { oid = "<object id>" }`.

## Schema

### Required

- `service_principal_id` (String) The federated principal the credential acts as. A change replaces the credential.
- `issuer` (String) The exact `iss`, starting with `https://`. A change replaces the credential.
- `subject` (String) The exact `sub`. A change replaces the credential.
- `audience` (String) The exact audience the realm declares for this issuer. A change replaces the credential.
- `claims` (Map of String) Exact claims besides issuer and subject, 1 to 10 entries. A change replaces the credential.

### Optional

- `description` (String) What it is for, at most 500 characters. A change replaces the credential.

### Read-Only

- `id` (String) The credential id.
- `created_at` (String) When the credential was bound.

## Import

```shell
terraform import xema_federated_credential.github_prod <service_principal_id>/<credential_id>
```

## Notes

- **Drift.** A credential withdrawn outside Terraform reads as removed, and the next plan binds it again.
- Destroy withdraws the credential: the next exchange under it is refused. One already gone is a successful destroy.
