# xema_org (Resource)

A Xema organization (tenant), managed through identity-api via the control plane.
Creating, updating and deleting an org is an installation operation: it uses the control-plane installation surface and needs a platform-admin token; the configured `org` is only the request's transport context. Installation authority does not imply org admin, and vice versa.

## Example

```terraform
# Creating an org is an installation operation: use a provider with a platform-admin token and no org.
resource "xema_org" "acme" {
  provider     = xema.operator
  name         = "acme"
  display_name = "Acme"

  # The org's first owner, applied only at creation. An existing verified account becomes the owner;
  # a new address gets an owner invitation and a set-password mail.
  owner = {
    email = "first.owner@acme.example"
  }
}

# Import by the org id (owner is not read back; an imported org has it null):
#   terraform import xema_org.acme <org id>
```

## Schema

### Required

- `display_name` (String) Human-readable organization name.
- `name` (String) Organization slug (realm-unique, lowercase). Immutable natural key.

### Optional

- `domain` (String) Optional org domain (unique within the realm).
- `metadata` (String) Optional free-form metadata as a JSON object.
- `owner` (Attributes) The org's first owner, a person named by email, applied only at creation. An existing verified account becomes the owner (member); a new address receives an owner invitation and a set-password mail (invited). A platform_owner claim never confers org membership. It is create-only: changing or removing it after creation does not replace the org and is never sent (a warning is shown); manage members through the org's membership. It is not read back, and an imported org has it null. Absent: the org is created without an owner. (see [below for nested schema](#nestedatt--owner))

If the owner was invited and the invitation mail was not sent, the apply succeeds with a warning naming the delivery outcome and reason (never the address): an org administrator must re-deliver the invitation.

### Read-Only

- `id` (String) Organization id (the control-plane physical id / identity org id).

<a id="nestedatt--owner"></a>
### Nested Schema for `owner`

Required:

- `email` (String) Email address of the first owner.
