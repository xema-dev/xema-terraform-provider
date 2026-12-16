# xema_authorization_binding (Resource)

One role definition or one capability bound to one principal in the organization, optionally at a scope and in an
environment, optionally until a time, optionally conditioned (`where`) and narrowed (`except`). It replaces
`xema_role_assignment` (removed in v1.0.0), which it extends with capability targets, `where` and `except`.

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
  (its identity id). `service:<id>` names a workload, not a service principal; the door accepts it on create but reads back `service-principal:<id>`, so the plan warns and the binding is replaced on every plan.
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

  # A service principal is a subject whose ref is "service-principal:<principalId>".
  principal = {
    kind = "subject"
    ref  = "service-principal:${xema_service_principal.pipeline.id}"
  }
}

# An installed biome's role, by its name: no role definition id to copy.
resource "xema_authorization_binding" "finance_managers" {
  target_kind = "named"
  role_name   = "field-reporting:finance-manager"

  principal = {
    kind = "team"
    ref  = xema_team.finance.id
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
  - `kind` (String) `membership`, `team`, `subject` or `principal_set`. A service principal is `kind = "subject"` with `ref = "service-principal:<principalId>"`.
  - `ref` (String) The principal's id.

### Optional

Every optional attribute replaces the binding when it changes.

- `target_kind` (String) `role` (default), `named` or `capability`.
- `definition_id` (String) The role definition id; required with `target_kind = "role"`, refused otherwise.
- `role_name` (String) An installed biome's role by its name, `<domain>:<role>` (a lower-case biome domain and a
  kebab-case role); required with `target_kind = "named"`, refused otherwise. See
  [Binding a biome's role by its name](#binding-a-biomes-role-by-its-name).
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

## Binding a biome's role by its name

A biome installed in the organization offers the roles its manifest declares as `<domain>:<role>`, for example
`field-reporting:finance-manager`. `target_kind = "named"` with `role_name` binds that role by its name, so the
configuration never copies a role definition id, which differs per organization and per install.

- **The plan checks the name.** A plan that creates the binding (a new resource or a replacement) asks the control
  plane whether a biome installed in the organization offers the role, by the same check a stack plan runs
  (`POST /control-plane/resources/authorization-binding/resolvable`). When none does, the plan fails on `role_name`
  with `ROLE_NAME_UNRESOLVED`, naming the biome and the role:

  ```text
  Error: Role name does not resolve
    ROLE_NAME_UNRESOLVED: Role "finance-managr" of biome "field-reporting" (field-reporting:finance-managr) is not
    offered in organization <org>: no biome installed in it declares that role. Install the biome, or name a role
    it declares.
  ```

  A name that is not `<domain>:<role>`, or that takes the reserved `builtin` domain, fails validation before any
  call. A control plane that predates the check answers 404; the plan then warns and the binding door judges the
  name at apply (400 `BINDING_TARGET_NOT_ADMITTED`, naming the biome and the role).
- **The name is resolved live.** The binding grants what the role grants now. When the biome is uninstalled, the
  binding stays and grants nothing; when it is installed again, the same binding grants again, with no new apply.
  A refresh of a standing binding does not re-check the name, so an uninstall never fails an unrelated plan.
- **Authority.** As for a role definition: the credential's own holdings must cover, and may delegate, the actions
  the role resolves to when the binding is written. The plan's check reads only; a service principal needs
  `authorization:role-definition.org.list@1` for it, which a create already needs.

## Import

Import by the binding id:

```shell
terraform import xema_authorization_binding.reviewers <binding-id>
```

An imported binding that has a `where` reads it in the door's form; write your configuration's `where` as the same
condition.

## Moving from xema_role_assignment

`xema_role_assignment` is removed in v1.0.0. Move each resource without destroying it (Terraform 1.8 or later); the
binding id is kept and no API call is made:

```terraform
moved {
  from = xema_role_assignment.reviewers
  to   = xema_authorization_binding.reviewers
}
```

Replace the old `resource "xema_role_assignment"` block by the `xema_authorization_binding` one in the same change.

## Moving from xema_standing_grant

`xema_standing_grant` is removed in v1.0.0 and has no `moved {}` path: a grant's binding has a different id than the
grant. Take the binding over without revoking it. Find its id in the console's bindings list (provenance "grant"),
then:

```terraform
removed {
  from = xema_standing_grant.example
  lifecycle {
    destroy = false
  }
}

import {
  to = xema_authorization_binding.example
  id = "<binding id>"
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
