# xema_installation_binding (Resource)

An installation role binding (Installation Owner or Installation Admin) of a person, through the authorization-api's
installation-binding door. It is managed as the signed-in owner: the provider token must be an Installation Owner's own
user token (not a service principal's) from the installation's home realm, and the door's refusal is shown as sent. It
needs the provider's `api_base_url`; it sends no org header and works with or without `org`. A bind that already stands
with the same terms is adopted (the apply warns), so apply converges; destroying the resource unbinds it. Changing
`until` to another instant replaces the binding (unbind, then bind), so changing it on the only durable Owner is refused: bind another
Owner first. Do not use `create_before_destroy` on it: the same key would conflict. The installation always keeps at
least one durable Installation Owner (an Owner without `until`).

## Example

```terraform
# The provider needs `api_base_url` (or XEMA_API_BASE_URL) for this resource, and its token must
# be an Installation Owner's own user token (not a service principal's). No org header is sent.

# Two durable owners (no `until`): the installation always keeps at least one.
resource "xema_installation_binding" "owner_ada" {
  subject = "user:cmx3h7u0p000x0ivy8u8ykjsz"
}

resource "xema_installation_binding" "owner_grace" {
  role    = "installation_owner"
  subject = "user:cmx3h7u0p000y0ivy9v9zlktb"
}

# An administrator until the end of the year. Changing `until` replaces the binding.
resource "xema_installation_binding" "admin_linus" {
  role    = "installation_admin"
  subject = "user:cmx3h7u0p000z0ivyaw0amluc"
  until   = "2027-12-31T23:59:59Z"
}

# Import by `<role>/<subject>`; the plan is empty when the configuration matches:
#   terraform import xema_installation_binding.owner_ada installation_owner/user:cmx3h7u0p000x0ivy8u8ykjsz
```

## Schema

### Required

- `subject` (String) The person bound, `user:<id>`. A change replaces the binding.

### Optional

- `role` (String) `installation_owner` (default) or `installation_admin`. A change replaces the binding.
- `until` (String) RFC 3339 timestamp the binding ends at; unset for no end. The door answers 409 for other terms on a live key, so a change to another instant replaces the binding; the same instant written another way (another offset) is no change.

### Read-Only

- `id` (String) `<role>/<subject>`, the key the binding is imported by.
- `binding_id` (String) The binding id the door minted.
- `created_by` (String) The subject that wrote the binding.
- `created_at` (String) When the binding was written (RFC 3339).

## Import

```shell
terraform import xema_installation_binding.owner_ada installation_owner/user:<id>
```

The id is `<role>/<subject>`, split on the first `/`.

## Notes

- Every user attribute replaces the binding. Do not use `create_before_destroy`: the new bind of the same key would conflict with the live one.
- Destroy unbinds. The door refuses to unbind the last durable Installation Owner (409 `INSTALLATION_LAST_OWNER`): add another `xema_installation_binding` with role `installation_owner` (no `until`), apply, then remove this one. The resource stays in state until then.
- A binding ended elsewhere leaves state on the next refresh; the next apply binds it again.
