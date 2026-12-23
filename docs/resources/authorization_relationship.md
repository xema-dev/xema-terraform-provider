# xema_authorization_relationship (Resource)

One admin-assignable relation granted to one member, one team or the organization's guests on one object of the
organization. It is the same grant an org admin makes in the console's Authorization screen. It ends with the member's
membership or the team, the object, or `expires_at`.

## Authority

- The credential running Terraform is a **person's token** (an org admin who may manage permissions) or an
  **org service principal's own token** for its own organization (`org` set to the principal's own organization).
- A service principal is first gated by the control plane: it must hold, through a role binding in the org (never a
  lend), every operation the verb reaches, or it is refused 403 `service-principal-lacks-receiving-operation`, naming
  the operation:
  - create: `authorization:relationship-assignment.create@1`;
  - read (refresh): `authorization:relationship-assignment.get@1`;
  - destroy: `authorization:relationship-assignment.get@1` and `authorization:relationship-assignment.end@1`.

  Create and end are manage-permissions actions, so the role's clause for them carries
  `where = { access = ["manage-permissions"] }`.
- Only relations the object's biome marks admin-assignable are accepted, else 422 `relation_not_admin_assignable`.
  `org-guests` is accepted only where the relation declares the organization's guests, else 422
  `tuple_not_admitted_by_model`. An object of another organization is 404 `object_not_in_org`.
- The organization and the authority come only from that credential. The resource has no org or authority field.
- A refusal (403, 404, 409 or 422) is final: the error shows its code and message, and Terraform does not retry or
  fall back.

## Example

```terraform
resource "xema_authorization_relationship" "guests_use_app" {
  object = {
    type = "app-platform_application"
    id   = "${var.org_id}|my-app"
  }
  relation = "granted_user"
  subject = {
    kind = "org-guests"
  }
}

resource "xema_authorization_relationship" "reviewers_use_app" {
  object = {
    type = "app-platform_application"
    id   = "${var.org_id}|my-app"
  }
  relation = "granted_user"
  subject = {
    kind = "team"
    ref  = xema_team.reviewers.id
  }
  expires_at = "2030-01-01T00:00:00Z"
}
```

## Schema

### Required

- `object` (Attributes) The object the relation is granted on. A change replaces the assignment.
  - `type` (String) The object type, as its biome declares it, e.g. `app-platform_application`.
  - `id` (String) The org-qualified object id `<orgId>|<id>`.
- `relation` (String) An admin-assignable relation of the object type, e.g. `granted_user`. A change replaces the
  assignment.
- `subject` (Attributes) Who the relation is granted to. A change replaces the assignment.
  - `kind` (String) `member`, `team` or `org-guests`.
  - `ref` (String) The user id for `member` or the team id for `team`; required for those, refused for `org-guests`.

### Optional

- `expires_at` (String) RFC 3339 end time. The same instant in another form is not a change. Left unset, a privileged
  or elevated relation ends at the longest the organization allows, and the provider reads that back; other relations
  have no end. A changed configured value replaces the assignment.

### Read-Only

- `id` (String) The assignment id.
- `assigned_by` (String) Who made the assignment, as the service reports it.
- `assigned_at` (String) When the assignment was made, as the service reports it.

An assignment has no update: any change replaces it. An assignment that has ended or expired reads as gone and is
removed from state.

## Access that already exists

- A share (or a guest default) of the same object, relation and subject is **adopted**: the create succeeds, the share
  becomes this assignment and ends at the later of its own end and the one the assignment would have. Destroying the
  resource then also ends the access the sharer gave.
- A create whose `expires_at` is earlier than that end, or that sets one where the access has none, is refused 409
  `expiry_shortens_access` and writes nothing. End or change the existing share first, or remove `expires_at` or set it
  no earlier than the share's end. The refusal is final and is not retried.
- An assignment an admin already made is not adopted: the create is refused 409
  `AUTHORIZATION_RELATIONSHIP_ALREADY_EXISTS`; import it by its assignment id.

## Import

Import by the assignment id:

```shell
terraform import xema_authorization_relationship.guests_use_app <assignment-id>
```

A grant first made in the console moves under Terraform this way, with no second assignment written. If a create's response is lost and the retry is refused 409
`AUTHORIZATION_RELATIONSHIP_ALREADY_EXISTS`, import the standing assignment by its id.
