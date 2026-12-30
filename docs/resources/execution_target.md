# xema_execution_target (Resource)

A place to run (execution target) of the provider's organization, through biome-host-api. It needs the provider's
`api_base_url` and `org`; platform places are not offered by the server yet. The data source of the same name reads a
place by `slug`: the organization's own, else the platform's.

## Who may manage it

The service decides. A person needs what the console asks of them. A machine login (service principal) needs a custom
role of its organization that names these operations exactly, and may manage only places the organization itself owns:

- `biome:runtime.execution-targets.list`, `.create`, `.update`
- `biome:runtime.execution-targets.retire` (destroy): `terraform destroy` of a place by a machine login needs a Xema
  that allows it and is refused before; until then a person retires the place in Xema
- `biome:runner-enrollment.runtimes.enrollments.list` (ending a drain, and taking a retired place back)

## Destroy

Destroy retires the place in one call. While anything uses it (a runner, a binding, a running job, an installed app or a
process) the service refuses, lists what uses it and changes nothing: the place keeps working and stays in state. The
provider drains nothing on its own. To let a place empty, set `draining = true`, apply, and destroy later.

## Taking a place back, and places shut by a person

A retired place keeps its slug. Declaring the slug again takes the place back, with a warning, only when it is retired
and has no working runner (`active` or `rotating`): the plain destroy and create again. In every other case (revoked
with working runners, draining, in service) the create fails and says the state: somebody may have shut it on purpose.
To manage such a place, import it; the import and the next apply are the explicit act. After an import, a draining place
shows `draining = true -> false` unless the configuration declares `draining = true`.

A place a person revoked while its runners stand stays in state with `status = "revoked"` and a warning, and Terraform
does not put it back in service: a person must reopen it, and `draining` stays `false` until then. Someone who may manage
the place reopens it with `PATCH /execution-targets/<slug>` of biome-host-api and the body `{"status":"provisioning"}`.
A revoked place with no working runner cannot be told from a retired one: it leaves the state, and declaring it again
takes it back.

The service takes no expected version on a change. A change a person makes between the provider's read and its write,
or after a plan was saved, can be overwritten, including a revoke: apply fresh plans, and check after an emergency act.

A place the service does not list is an error, never taken as gone, and so is a provider speaking for another
organization than `org_id`.

## Example

```terraform
# The provider needs `org` and `api_base_url`.

resource "xema_execution_target" "build" {
  slug               = "build"
  display_name       = "Build machines"
  isolation          = "container"
  locality           = "customer-private"
  min_trust_tier     = "untrusted"
  max_trust_tier     = "trusted"
  allowed_localities = ["customer-private"]

  labels = {
    pool = "build"
  }
}

# Reads a place by slug: the organization's own, else the platform's.
data "xema_execution_target" "managed" {
  slug = "xema-managed"
}
```

## Schema

### Required

- `slug` (String) The place's name, unique in the organization; the import id. A change replaces the place.
- `display_name` (String) The name shown to people.
- `isolation` (String) `none`, `process`, `container` or `vm`.
- `locality` (String) `cloud`, `customer-private` or `gpu`.
- `min_trust_tier` (String) `untrusted`, `verified`, `trusted` or `system`.
- `max_trust_tier` (String) `untrusted`, `verified`, `trusted` or `system`.
- `allowed_localities` (Set of String) At least one of `cloud`, `customer-private`, `gpu`.

### Optional

- `labels` (Map of String) Labels of the place. The whole map is managed; default empty.
- `max_data_classification` (String) `public`, `internal`, `confidential`, `secret` or `regulated`; unset for no stated maximum.
- `is_default` (Boolean) Whether it is the organization's default place. Unset means not managed here. Set `true` on at most one place; the service takes the default from the earlier one.
- `draining` (Boolean) Whether the place takes no new work. Default `false`.

### Read-Only

- `id` (String) The id the service minted.
- `org_id` (String) The organization it belongs to.
- `status` (String) `provisioning`, `active`, `draining`, `failed` or `revoked`.
- `owner_space_kind` (String) `org`.
- `operator_kind` (String) Who operates the place, as the organization's place states it.
- `credential_delivery` (String) How a runner of the place receives its credential.

## Import

```shell
terraform import xema_execution_target.build build
```

## Notes

The service has no precondition on a change, so the provider sends only the attributes that differ. A change made
elsewhere shows in the next plan and the apply puts the configuration back.
