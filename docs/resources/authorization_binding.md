# xema_authorization_binding (Resource)

One role definition or one capability bound to one principal in the organization, optionally at a scope and in an
environment, optionally until a time, optionally conditioned (`where`) and narrowed (`except`). It replaces
`xema_role_assignment`, which it extends with capability targets, `where` and `except`.

## Authority

- The credential running Terraform is a **person's token** (an administrator who may confer the binding) or an
  **org service principal's own token** (a pipeline, with `org` set to the principal's own organization). A service
  principal's token that acts for someone else, or names another organization, is refused.
- A service principal is first gated by the control plane: it must hold, through a role binding in the org (never a
  lend), every operation the verb reaches, or it is refused 403 `service-principal-lacks-receiving-operation`, naming
  the operation:
  - create: `authorization:binding.create@1` and `authorization:role-definition.org.list@1`;
  - read (refresh): `authorization:binding.list@1` and `authorization:binding.get@1`;
  - destroy: `authorization:binding.get@1` and `authorization:binding.end@1`.

  `binding.create` and `binding.end` are guarded (manage-permissions) actions, so the role's clause for them carries
  `where = { access = ["manage-permissions"] }`.
- The binding door then judges every create and every destroy, for a role or a capability target, by the credential's
  own holdings: it binds or unbinds only what every operation granted is one those holdings hold and may delegate,
  else 403 `CONFERRAL_NOT_COVERED`, naming the operations.
- An org service principal is named as a principal by `principal = { kind = "subject", ref = "service-principal:<id>" }`
  (its identity id; the door also accepts `service:<id>` and stores the `service-principal:` form).
- The organization and the authority come only from that credential. The resource has no org or authority field.
- A refusal by the door (403, for example `BINDING_AUTHORITY_NOT_ADMITTED` or `TOKEN_CLASS_NOT_PERMITTED`) is final:
  the error shows its code and message, and Terraform does not retry or fall back.

## Example

```terraform
resource "xema_authorization_binding" "reviewers" {
  definition_id = xema_role.reviewer.id

  principal = {
    kind = "team"
    ref  = xema_team.reviewers.id
  }

  environment_ref = "env-staging"
  until           = "2030-01-01T00:00:00Z"
}

resource "xema_authorization_binding" "pipeline" {
  definition_id = xema_role.reviewer.id

  # A service principal is a subject whose ref is "service:<principalId>".
  principal = {
    kind = "subject"
    ref  = "service:${xema_service_principal.pipeline.id}"
  }
}

resource "xema_authorization_binding" "billing_reader" {
  target_kind = "capability"
  capability  = "billing.read"

  principal = {
    kind = "membership"
    ref  = "membership-id"
  }

  where  = jsonencode({ attr = "env", neq = "prod" })
  except = ["billing.refund"]
}
```

## Schema

### Required

- `principal` (Attributes) The principal that holds the binding. A change replaces the binding.
  - `kind` (String) `membership`, `team`, `subject` or `principal_set`. A service principal is `kind = "subject"` with `ref = "service:<principalId>"`.
  - `ref` (String) The principal's id.

### Optional

Every optional attribute replaces the binding when it changes.

- `target_kind` (String) `role` (default) or `capability`.
- `definition_id` (String) The role definition id; required with `target_kind = "role"`, refused otherwise.
- `capability` (String) The capability; required with `target_kind = "capability"`, refused otherwise.
- `scope_ref` (String) The scope the binding is held at. Unset is the organization root, which reads back.
- `environment_ref` (String) The environment the binding is held in. Unset is every environment.
- `until` (String) RFC 3339 end time. The same instant in another form is not a change.
- `where` (String) A JSON object condition (use `jsonencode`).
- `except` (Set of String) Entries the binding is narrowed by (at most 64).

### Read-Only

- `id` (String) The binding id.
- `where_normalized` (String) The door's read-back form of `where`, as last observed.
- `actions` (Set of String) The actions the binding resolves to, as the service reports them.
- `resolution_state` (String) The binding's resolution state. `held_widening` means the binding exists but is held;
  a refresh then warns.

## Import

Import by the binding id:

```shell
terraform import xema_authorization_binding.reviewers <binding-id>
```

An imported binding that has a `where` reads it in the door's form; write your configuration's `where` as the same
condition.

## Moving from xema_role_assignment

`xema_role_assignment` is deprecated and is removed in the next major provider release, after this move path has
shipped (XEMA-11966). Move each resource without destroying it; the binding id is kept:

```terraform
moved {
  from = xema_role_assignment.reviewers
  to   = xema_authorization_binding.reviewers
}
```

## Notes

- **Replacing a binding leaves a grant gap.** A binding cannot be updated, so any change replaces it. Terraform
  destroys the old binding and then creates the new one (a create-before-destroy would be refused as the same
  binding), so the principal holds nothing between the two. Plan changes to live grants for a window where that is
  acceptable.
- **A create never adopts an existing binding.** When a live binding with the same terms already stands, the create
  fails with a 409 (`AUTHORIZATION_BINDING_ALREADY_EXISTS`) naming that binding's id and the command to take it over:
  `terraform import xema_authorization_binding.<name> <binding-id>`. Destroy then ends only what Terraform made or
  imported.
- **`where` and the door.** The door stores `where` in its own normal form. The provider keeps what you declared while
  the door's form is unchanged since the last read (`where_normalized`), so the rewrite is never a diff. A change made
  outside Terraform shows as a diff and replaces the binding.
- A binding that is ended, lapsed (past `until`) or gone reads as removed, and the next plan re-creates it.
- Destroy ends the binding; one that is already gone (404) is a successful destroy.
