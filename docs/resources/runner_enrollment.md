# xema_runner_enrollment (Resource)

A runner enrolled on a place to run, through biome-host-api. It needs the provider's `api_base_url`. With `org` it uses
the organization's routes; without `org` the platform's.

## Who may manage it

The service decides. A machine login may list, add and drain the runners of its organization's own places, never of a
member's own place or of one of Xema's. A machine login (service principal) needs a custom role of its organization that names the exact
operations: `biome:runner-enrollment.runtimes.enrollments.list`, `.create` and `.drain`. The platform routes are for a
person only.

A machine login also needs a biome-host-api that admits machine logins on enroll and drain; an older one refuses it.

## The one-time code

The code that pairs the machine never enters Terraform state, plan output or logs. After the create the runner waits in
`pending_claim`, and a person gets the code in Xema with "new code" on the runner. An expired code (`claim_expired`) changes
nothing in the plan: a person asks for a new one. "Confirm the machine is gone" is a person's act too.

## Destroy

Destroy drains the runner: it takes no new work and is revoked. The provider waits up to 5 minutes for `revoked`,
because the name is free only then. If that does not come, the destroy fails and the runner stays in state; when the
machine no longer exists, a person ends it on the runner ("confirm the machine is gone" for an organization, "revoke"
for the platform) and you destroy again.

Only a runner the service lists as `revoked` leaves the state. A runner missing from the list of its place, on a refresh
or a destroy, is an error and stays in state: check the provider's `org`, and if the runner is really gone run
`terraform state rm <address>`.

## Replacement

A replacement drains, and so revokes, the live runner first, and enrolls after. Values that can be checked are refused
at plan; the service can still refuse the new runner (for example an environment the organization does not have), and
the old one is then already gone. `create_before_destroy` cannot work with the same name, which is free only once the
old runner is revoked. A token already on the machine stays valid for up to 300 seconds after the runner ends.

## Example

```terraform
# The provider needs `api_base_url`. With `org` the runner is the organization's.

resource "xema_runner_enrollment" "build_1" {
  execution_target_id     = xema_execution_target.build.id
  name                    = "build-1"
  allowed_environment_ids = ["development"]
  max_trust_tier          = "trusted"
  allowed_localities      = ["customer-private"]
  allowed_kinds           = ["local"]
}
```

## Schema

### Required

- `execution_target_id` (String) The id of the place the runner serves.
- `name` (String) The runner's name, unique among the runners that are not revoked.
- `allowed_environment_ids` (Set of String) The environments it may work for, as slugs; at least one.
- `max_trust_tier` (String) `untrusted`, `verified`, `trusted` or `system`.
- `allowed_localities` (Set of String) Exactly one of `cloud`, `customer-private`, `gpu`.
- `allowed_kinds` (Set of String) Exactly one of `local`, `cloud`, `customer-edge`, `gpu`, `sandbox`, `ci`, `mcp-external`.

### Optional

- `work_kinds` (Set of String) `jobs` and `processes`. Default `["jobs"]`.
- `in_flight_policy` (String) `cancel` (default) or `allow_current`.

### Read-Only

- `id` (String) The id the service minted.
- `observed_state` (String) The state the service reports, such as `pending_claim` or `active`.
- `claim_expired` (Boolean) Whether the one-time code ran out before the machine paired.

Every attribute replaces the runner when it changes: the service has no change of a runner.

## Import

```shell
terraform import xema_runner_enrollment.build_1 <place id>/<enrollment id>
```

The organization's list does not state `allowed_environment_ids`, `max_trust_tier`, `allowed_localities` or
`allowed_kinds`. After an import they are empty, and the first apply records what the configuration declares without
changing the runner; a change made elsewhere to them does not show.
