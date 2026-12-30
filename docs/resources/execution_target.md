# xema_execution_target (Resource)

A place to run (execution target) of the provider's organization, through biome-host-api. It needs the provider's
`api_base_url` and `org`; platform places are not offered by the server yet. The data source of the same name reads a
place by `slug`: the organization's own, else the platform's.

## Who may manage it

The service decides. A person needs what the console asks of them. A machine login (service principal) needs a custom
role of its organization that names these operations exactly, and may manage only places the organization itself owns.
Creating or changing a place by a machine login needs a Xema that allows it and is refused before; until then a person
does it in Xema.

- `biome:runtime.execution-targets.list`, `.create`, `.update`
- `biome:runtime.execution-targets.retire` (destroy): `terraform destroy` of a place by a machine login needs a Xema
  that allows it and is refused before; until then a person retires the place in Xema
- `biome:runner-enrollment.runtimes.enrollments.list` (ending a drain)

## Destroy

Destroy retires the place in one call. While anything uses it (a runner, a binding, a running job, an installed app or a
process) the service refuses, lists what uses it and changes nothing: the place keeps working and stays in state. The
provider drains nothing on its own. To let a place empty, set `draining = true`, apply, and destroy later.

## Replacing a place, and a drain that fails at create

By default a replacement (`-replace`, a tainted resource, or a slug changed and then changed back) retires the old place
first and then fails on the slug that is taken, its own or the earlier one. With `lifecycle { create_before_destroy =
true }` it fails before anything is retired.

A create with `draining = true` whose drain fails leaves the new place in state, tainted. To keep it, run
`terraform untaint <address>`, then apply again, which drains it. Applying without that replaces it, which shuts the
place for good: only a person can turn it on again.

## Retired and shut places, and taken slugs

A place that reads `status = "revoked"`, retired or shut in an emergency, is final for Terraform. It stays in state, each
plan warns, no change the configuration states is applied to it, and nothing turns it on again: a person does that in
Xema (someone who may manage it sends `PATCH /execution-targets/<slug>` to biome-host-api with the body
`{"status":"provisioning"}`), after which the next plan applies the configuration. Or take it out of the configuration:
`terraform state rm`, or destroy it, which changes nothing in Xema. A machine login may still end a drain. A maximum
data classification that is set or removed shows as a change on such a place at each plan and is not applied; a change
from one value to another shows only the warning.

A retired place keeps its slug. A create of a taken slug fails and says the place's state: somebody may have shut it on
purpose. To manage it, import it (a revoked one after a person turned it on), or choose a new slug. After an import, a
draining place shows `draining = true -> false` unless the configuration declares `draining = true`.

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
