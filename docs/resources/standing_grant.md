# xema_standing_grant (Resource)

A standing capability grant in the organisation, written without per-invocation approval (for example a service
principal's `biome:install@1`), through the authorization-api org-admin grant routes the xema-web role grant form uses
(`orgAdmin.grant.createStanding`, the grant list, `orgAdmin.grant.revoke`). It needs the provider's `api_base_url`. The
API admits the write only for a person's own org-admin credential; its refusal is shown as sent.

## Example

```terraform
resource "xema_standing_grant" "ci_install" {
  subject_kind = "service_principal"
  subject_ref  = xema_service_principal.ci.id
  capability   = "biome:install@1"
  environment  = "production"

  reason = "The release pipeline installs the acme-* biomes from the develop channel."

  where = jsonencode({ each = "target", in = ["space:org-root"] })
}
```

## Schema

### Required

- `subject_kind` (String) The kind of subject the grant is for, for example `service_principal` or `user`. A change replaces the grant.
- `subject_ref` (String) The subject the grant is for. A change replaces the grant.
- `capability` (String) The capability, for example `biome:install@1`. A change replaces the grant.
- `environment` (String) The environment slug the grant applies in. A change replaces the grant.
- `reason` (String, Write-only) Why the grant is written without per-invocation approval. Stored by the API on the grant and in its audit entry, never returned, so never in the plan or state. Needs Terraform 1.11 or later.

### Optional

- `where` (String) A JSON object (use `jsonencode`) that scopes the grant. The API stores its admitted form; the declared form is kept while that form is unchanged. A change replaces the grant.
- `credential_binding_id` (String) The credential binding the grant explicitly points at. A change replaces the grant.

### Read-Only

- `id` (String) The grant id.
- `where_normalized` (String) The API's form of `where`, as last observed.

## Import

```shell
terraform import xema_standing_grant.ci_install <grant-id>
```

Import reads the grant from the org's grant list. `reason` is write-only and never returned, so an import plans no
change for it.

## Notes

- A grant has no field to change: any change replaces it (revoke, then create).
- Destroy revokes the grant. If the revoke answers 404, the destroy succeeds only when the grant list confirms the grant is gone; otherwise it is an error and the resource stays in state. A grant revoked elsewhere leaves state on the next refresh.
- The provider checks no credential kind: the API refuses a service or delegation token, a missing capability or a
  grant above the caller's authority, and the error shows its status, code and message.
