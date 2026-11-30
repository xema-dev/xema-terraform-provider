# xema_service_consent (Resource)

The consent right an org administrator lends a service principal, so pipeline installs settle a grant widening
automatically (biome-host `serviceConsent.lend` and `serviceConsent.revoke`). It needs the provider's `api_base_url`.

The API admits the lend only for a person's own user token holding `biome:service-consent.lend@1` (org administrators
by default), never a service or delegation token. The provider does not check the credential: a refusal is shown as
sent, with its status, code and message. The lend rests on that administrator's own authority and ends when it is
revoked or their rights end.

## Example

```terraform
resource "xema_service_consent" "ci" {
  principal = xema_service_principal.ci.id
}
```

## Schema

### Required

- `principal` (String) The service principal id the right is lent to. A change replaces the lend.

### Read-Only

- `id` (String) The principal id.
- `lender_subject_id` (String) The administrator whose own authority the lend rests on.
- `delegation_state` (String) The delegation state the lend answered with (`held` while live).
- `lent_at` (String) When the lend was made.

## Notes

- The API has no read for a lend, so the provider keeps the state the lend answered with and does not detect a
  revocation made elsewhere.
- Destroy revokes the lend; only the API's `SERVICE_CONSENT_NOT_LENT` 404 (none lent) is a successful destroy; any other 404 is an error and the resource stays in state.
- There is no import and no data source: the API offers no read.
