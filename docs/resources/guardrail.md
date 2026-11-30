# xema_guardrail (Resource)

A guardrail narrows the authority roles confer in the organization. `effect = "cap"` makes it a **boundary**: a
ceiling no role or binding exceeds (there is no separate boundary resource). `deny` refuses, `ask` asks for approval
and `require` demands a requirement.

## Authority

- The credential running Terraform is the caller of the guardrail routes, so the door judges the person running
  Terraform. The organization comes only from that credential; the resource has no org field.
- A refusal by the door (403) is final: the error shows its code and message, and Terraform does not retry.
- Only guardrails the **organization** set are managed here. A guardrail a deployment or an installation set is read as
  absent and is refused by update and destroy: it changes only in its own configuration.

## Example

```terraform
resource "xema_guardrail" "guest_ceiling" {
  effect = "cap"

  applies = {
    actions      = ["project.read", "document.read"]
    subject_kind = "guest"
  }
}
```

## Schema

### Required

- `effect` (String) One of `deny`, `ask`, `cap` or `require`; `cap` is a boundary. A change replaces the guardrail.
- `applies` (Attributes) What the guardrail applies to. A change replaces the guardrail.
  - `actions` (Set of String, required) The actions (globs) it applies to; between 1 and 64. The door keeps them
    sorted and unique, so their order and repetition are never a diff.
  - `principals` (Set of Attributes) Named principals (at most 64); unset is every principal. Each is `kind`
    (`membership`, `team` or `subject`) and `ref`.
  - `subject_kind` (String) Narrows it to `agent`, `guest`, `workload` or `person`; unset is every kind.
  - `environment_ref` (String) Narrows it to one environment; unset is every environment.

### Optional

- `scope_ref` (String) The Space ref the guardrail binds at (`xema://orgs/<org>` or
  `xema://orgs/<org>/projects/<project>`). Unset is the organization root, which reads back. A change replaces the
  guardrail.
- `parameters` (String) A JSON object for the effect (use `jsonencode`). Changes in place; the declared form is kept
  while the door's is the same JSON. Removing it replaces the guardrail.
- `until` (String) RFC 3339 end time, after which the guardrail binds nowhere; unset for no end. Changes in place. The
  same instant in another form is not a change.

### Read-Only

- `id` (String) The guardrail id.

## Import

Import by the guardrail id:

```shell
terraform import xema_guardrail.guest_ceiling <guardrail-id>
```

## Notes

- **Replace versus update.** Only `parameters` and `until` change in place. Another `scope_ref`, `effect` or `applies`
  replaces the resource: the door ends the old guardrail and writes a new one under a new id. Terraform destroys the
  old one and then creates the new one, so the guardrail does not bind between the two. Plan a change to a boundary
  for a window where that is acceptable.
- **Drift.** A change made outside Terraform shows as a diff against the configuration. A guardrail that is ended,
  past its `until` or gone reads as removed, and the next plan re-creates it.
- Destroy ends the guardrail; one that is already gone is a successful destroy.
