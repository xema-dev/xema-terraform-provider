# xema-terraform-provider

A [Terraform](https://www.terraform.io) provider for the [Xema](https://xema.dev)
platform — Xema-as-Code. It binds to the Xema **control-plane-api** and lets you
declare Xema platform resources as Terraform configuration, with Terraform owning
state and drift detection.

## Provider configuration

The provider talks to a single control-plane endpoint with a bearer token. With
`org` set it acts inside that one org (org-admin token). Without `org` it runs in
**operator mode** (platform-admin token). Each attribute has an environment-variable
fallback.

| Attribute  | Env var          | Description                                   |
| ---------- | ---------------- | --------------------------------------------- |
| `endpoint` | `XEMA_ENDPOINT`  | Gateway URL of control-plane-api, which should be https (a plain http URL sends the token unencrypted, warns, and is refused from the next major version): `https://api.<installation-domain>/api/control-plane-api` (dev: `https://api.dev.xema.dev/api/control-plane-api`); the provider appends `/control-plane/...` itself. |
| `org`      | `XEMA_ORG`       | Xema organization id (optional; omit for operator mode). |
| `api_base_url` | `XEMA_API_BASE_URL` | Gateway base URL, as the `xema` CLI uses it: a service is reached at `<api_base_url>/<service-name><path>`. Needed by the resources the table below marks `gateway`; they refuse without it. |
| `token`    | `XEMA_TOKEN`     | Static bearer token (sensitive; expires and is never renewed): org-admin, or platform-admin in operator mode. A pipeline's own service-principal token works for `xema_biome_install` (see below). |
| `client_id` | `XEMA_CLIENT_ID` | client_credentials mode: the service principal's client id. |
| `client_secret` | `XEMA_CLIENT_SECRET` | client_credentials mode: its client secret (sensitive). |
| `token_endpoint` | `XEMA_TOKEN_ENDPOINT` | client_credentials mode: the OAuth token endpoint. |
| `service_principal_id` | `XEMA_SERVICE_PRINCIPAL_ID` | federated mode: the federated service principal the pipeline acts as. |
| `realm` | `XEMA_REALM` | federated mode: the realm that declares the CI issuer. |
| `oidc_audience` | `XEMA_OIDC_AUDIENCE` | federated mode: the audience the realm declares for the CI issuer. |

### Authentication modes

Authenticate in exactly one way, each by its complete set of inputs. None, a partial
set or several modes is a configuration error that names the variables.

- **Static token**: `token` / `XEMA_TOKEN`. The token is used as is and is never renewed.
- **refresh_token** (a person's login): `refresh_token`, `refresh_client_id`, `refresh_token_endpoint` (or `XEMA_REFRESH_TOKEN`, `XEMA_REFRESH_CLIENT_ID`, `XEMA_REFRESH_TOKEN_ENDPOINT`). The refresh token `xema login` stored (the realm client needs `offline_access`) is exchanged for an access token before every expiry, so a long apply outlives it. A refused exchange fails and asks for a new login.
- **client_credentials**: `client_id`, `client_secret`, `token_endpoint` (or their `XEMA_*`
  variables). The provider mints a service token with scope `audience:platform` and
  mints a new one before it expires, so an apply longer than the token's lifetime keeps working.
- **Federated** (no stored secret): `service_principal_id`, `realm`, `oidc_audience` (or their
  `XEMA_*` variables) and `api_base_url`. The provider takes the CI platform's OIDC token for
  `oidc_audience`, from GitHub Actions (`ACTIONS_ID_TOKEN_REQUEST_URL` and
  `ACTIONS_ID_TOKEN_REQUEST_TOKEN`, set for a job with `permissions: id-token: write`) or, if those
  are absent, from the file named by `XEMA_OIDC_TOKEN_FILE`. It exchanges the token at identity-api
  (`<api_base_url>/identity-api/service-principal-federation/token`) for a 15-minute service token,
  and exchanges a fresh OIDC token before that one expires. A refusal (`400 invalid_grant`) means
  the principal's `xema_federated_credential` (issuer, subject, audience, pinned claims) does not
  match the token, or the realm does not declare the issuer for that audience.

```hcl
terraform {
  required_providers {
    xema = {
      source = "xema-dev/xema"
    }
  }
}

provider "xema" {
  endpoint = "https://api.dev.xema.dev/api/control-plane-api"
  org      = "org_123"
  token    = var.xema_token
}
```

### A pipeline's service-principal token

A pipeline can apply some resources with its own service-principal token
instead of a person's: set `org` (the provider sends it as `X-Xema-Org-Id`) and
pass the token through `XEMA_TOKEN` from the pipeline's secret store, never in
the configuration. The control plane's service lane admits it for
`xema_biome_install`, `xema_org_setting`, `xema_credential_binding`,
`xema_credential_default` and `xema_authorization_binding`; any other resource
needs an org-admin person token. For each verb the principal must hold, through
a role binding in the org (never a lend), every operation that verb reaches;
without one the control plane refuses it 403
`service-principal-lacks-receiving-operation`, naming the operation.

The provider takes a ready bearer token; it mints none. The pipeline gets one
with the OAuth client-credentials grant against the principal's
`token_endpoint`, and **must request `scope=audience:platform`**: without it the
token has no control-plane audience and every call is refused with 401.

For `xema_authorization_binding` the principal needs:

- create: `authorization:binding.create@1` and `authorization:role-definition.org.list@1`;
- read (refresh): `authorization:binding.list@1` and `authorization:binding.get@1`;
- destroy: `authorization:binding.get@1` and `authorization:binding.end@1`.

`binding.create` and `binding.end` are guarded (manage-permissions) actions, so
the role's clause for them carries `where = { access = ["manage-permissions"] }`.
Beyond that gate, the binding door judges every create AND destroy by the
principal's own holdings: it may bind or unbind a role, or a capability, only
when every operation it grants is one the principal's own bindings hold and may
delegate; otherwise it is refused 403 `CONFERRAL_NOT_COVERED`, naming the
operations.

For `xema_biome_install` the service needs two grants in that org:

- `biome:install@1`, to be admitted at all (without it the install is refused
  with `service-principal-lacks-install`). It is an admin-access action, so its
  role clause carries `where = { access = ["admin"] }`; without that the role is
  refused with `400 BINDING_RESOLVES_TO_NOTHING`;
- `authorization:installation-consent.decide@1`, held through a role, to give
  consent (`accept_permissions = true`). It is a guarded (manage-permissions)
  action, so the role's clause carries `where = { access = ["manage-permissions"] }`
  and `bound = "grantor"` (see `examples/main.tf`); without them the binding is
  refused with 400 `BINDING_RESOLVES_TO_NOTHING`.

An org admin declares the roles and their `xema_authorization_binding`s once, with a
person's credential.

```hcl
# In the pipeline: XEMA_ENDPOINT, XEMA_ORG and XEMA_TOKEN (the service token) come from the environment.
provider "xema" {}

resource "xema_biome_install" "slack" {
  biome_id           = "slack-connector"
  accept_permissions = true
}
```

### Operator mode and the two-provider pattern

Operator mode needs a realm `platform_admin` user token (a user JWT, not a service token); the control plane relays it to identity-api, which authorizes the acting human. No `X-Xema-Org-Id` header is required or sent.

Only `xema_org` is installation-scoped. Every other resource and data source,
including `data.xema_org`, is org-scoped. Without `org` the provider never falls
back to a default org: any org-scoped resource or data source fails at plan with
"this resource is org-scoped; configure the provider with org".

To create the first org and then manage what lives in it, use two providers: an
aliased operator provider with no `org`, and an org-scoped provider whose `org`
is the created org's id.

```hcl
provider "xema" {
  alias    = "operator"
  endpoint = "https://api.dev.xema.dev/api/control-plane-api"
  token    = var.platform_admin_token
}

resource "xema_org" "acme" {
  provider     = xema.operator
  name         = "acme"
  display_name = "Acme"
}

provider "xema" {
  endpoint = "https://api.dev.xema.dev/api/control-plane-api"
  org      = xema_org.acme.id
  token    = var.org_admin_token
}

resource "xema_project" "demo" {
  name = "demo"
}
```

A single `terraform apply` from empty state works: Terraform accepts the unknown
`org` at plan, plans the org-scoped resources against it, and configures the
second provider with the real id once `xema_org.acme` exists (verified with
Terraform against a mock control plane, create and destroy). The org-scoped
provider holds no usable client until then, so nothing can reach the control
plane with a guessed org. Data sources read through a provider whose `org` is still
unknown at plan were not exercised; if you hit a problem there, or prefer separate blast radii, split
into two stages (one state creates the org, a second takes `org` from its output).

## Resources

Each resource kind below has a matching data source (`data.xema_<kind>`) that reads by `id`. `data.xema_project` also accepts `managed_key` (exactly one of the two), e.g. `data "xema_project" "gim" { managed_key = "forge:gim" }`; it requires exactly one matching project in the org and errors on none or several.

A service-managed project is declared with `managed_key`:

```hcl
resource "xema_project" "gim" {
  name        = "GIM"
  managed_key = "forge:gim"
}
```

project-registry accepts a `managedKey` only from a workload, never from a person
directly (403 `PROJECT_MANAGED_KEY_WORKLOAD_REQUIRED`). The provider sends the key
to the control plane, and control-plane-api is that workload: it creates the project
presenting the caller's own context, so the provider's org-admin token is what
authorizes it, and no person is seeded as the project's member. The create is
get-or-create on the key: a project that already holds it is adopted (with a
warning) and its name and description are set to the configuration. An adopted
project, or one imported, survives `terraform destroy`: destroy removes it from state
with a warning and never deletes it; a project the resource created is deleted. The key is fixed
at create, so setting or changing it replaces the project; the `installation`
namespace is reserved and refused.

| Terraform                       | Kind                    | Backing service       |
| ------------------------------- | ----------------------- | --------------------- |
| `xema_project`                  | `project`               | project-registry-api  |
| `xema_provider`                 | `provider`              | llm-registry-api      |
| `xema_model`                    | `model`                 | llm-registry-api      |
| `xema_model_strategy`           | `model-strategy`        | llm-registry-api      |
| `xema_model_resolution_rule`    | `model-resolution-rule` | llm-registry-api      |
| `xema_org_model_default`        | `org-model-default`     | llm-registry-api      |
| `xema_directory_binding`        | `directory-binding`     | identity-api          |
| `xema_agent`                    | `agent`                 | llm-registry-api      |
| `xema_skill`                    | `skill`                 | skill-registry-api    |
| `xema_role`                     | `role`                  | authorization-api     |
| `xema_authorization_binding`    | `authorization-binding` | authorization-api     |
| `xema_authorization_relationship` | `authorization-relationship` | authorization-api |
| `xema_guardrail`                | `guardrail`             | authorization-api     |
| `xema_service_principal`        | `service-principal`     | identity-api          |
| `xema_federated_credential`     | (sub-resource of `service-principal`) | control-plane-api |
| `xema_team`                     | `team`                  | authorization-api     |
| `xema_environment`              | `environment`           | authorization-api     |
| `xema_space`                    | `space`                 | space-registry-api    |
| `xema_org`                      | `org`                   | identity-api          |
| `xema_deliverable_spec`         | `deliverable-spec`      | deliverable-specs-api |
| `xema_biome_install`            | `biome-install`         | biome-host-api        |
| `xema_portal`                   | `portal`                | app-runtime-api       |
| `xema_public_exposure`          | `public-exposure`       | biome-host-api        |
| `xema_org_setting`              | `org-setting`           | space-registry-api    |
| `xema_credential_binding`       | `credential-binding`    | credential-broker-api |
| `xema_credential_default`       | `credential-default`    | space-registry-api    |
| `xema_egress_destinations`      | `egress-destinations`   | biome-host-api        |
| `xema_connection`               | `connection`            | connector-gateway-api |
| `xema_connector_credential_binding` | `credential-binding` | credential-broker-api |
| `xema_service_consent`          | (gateway, no kind)      | biome-host-api        |
| `xema_installation_binding`     | (gateway, no kind)      | authorization-api     |
| `xema_execution_target`         | (gateway, no kind)      | biome-host-api        |
| `xema_runner_enrollment`        | (gateway, no kind)      | biome-host-api        |
| `xema_org_runtime_image`        | (gateway, no kind)      | workspace-orchestrator-api |
| `xema_org_runtime_boot_image`   | (gateway, no kind)      | workspace-orchestrator-api |
| `xema_process_org_image`        | (gateway, no kind)      | biome-host-api        |

Opaque object/array fields (e.g. `metadata`, `config_json`, `branding`,
`lockfile`, `integrations`, `resources`, `access_grants`) are typed as
normalized JSON strings — Terraform compares them semantically, so formatting
or key-order differences never show as drift.

> **`xema_org`** (resource) is installation-scoped: creating, updating and
> deleting an org uses the control-plane installation routes, needs a
> platform-admin token, and works in operator mode (no `org`). Installation authority
> never implies org admin, and vice versa. An org admin reads their own org via
> the `xema_org` data source.
> **`xema_model_strategy`** is a named container of rules: its `rules` set is the
> strategy's complete rule set, replaced as a whole on each apply (`rules = []`
> for none). The declared `rules` set is authoritative: apply replaces the
> strategy's rules, including any change made since Terraform's refresh. Only
> the control plane's own read-write window is guarded by the strategy's version.
> Each rule targets a model id (`target_model_id`) and has the same body as
> **`xema_model_resolution_rule`**, which declares an org-level rule only.
> **`xema_org_model_default`** is the organization's one default model: one per
> org, set by `model_id`, and destroying it unsets the default.
> **`xema_directory_binding`** is the organization's one external-directory
> binding (id is the org id; import with it): `provider_ref`,
> `application_client_id`, a `member_claim` (`kind` `GROUP` or `APP_ROLE`, and a
> set of `sources`, at least one: each
> `{ id, value?, org_role?, biome_roles? }`). `org_role` is `org_owner`,
> `org_admin` or `org_member`, on any of the sources; `value` is required for
> `APP_ROLE` and refused for `GROUP`. Set `id` on every source: the control
> plane refuses a source without one today, so an `APP_ROLE` source keyed by its
> `value` alone cannot be applied yet. `biome_roles` is a set of
> `{ biome, role }`, the biome roles the source grants. A role its biome does
> not list as `directoryAssignable` grants nothing although the apply succeeds.
> It needs an identity-api and a control plane that accept `biomeRoles`: an
> older control plane drops the field, so the apply fails with an inconsistent
> result, no biome role is granted and the rest of the binding is still written.
> **Switches:** this provider sets neither the membership gate nor the role
> mapping. On create identity-api turns the gate on, and the mapping on when
> some source has an `org_role`; an update keeps the stored values. With the
> gate on, an invited or administrator-added member who holds a source is taken
> over as a directory member at sign-in and gets its biome roles; only if the
> gate was switched off outside Terraform do such members need the mapping on to
> get them. With both on, a person who holds only sources without `org_role` is
> decided as `org_member`, so an invited admin is lowered to member at sign-in
> (an owner set by hand is exempt). `sources` is a set, so the order written
> never drifts against the server's id-sorted answer. Any change updates it in
> place, and destroying it removes the binding but leaves memberships untouched.
> **`xema_public_exposure`** (and `data.xema_public_exposure`, which takes no `id`) is the installation's one public-exposure setting
> (id `installation`; import with that id): the hosts and path prefixes that
> expose public operations, and their CORS origins. Only the installation owner
> may write it (403 otherwise). The declared `entries` replace the whole
> document, an unchanged document writes nothing, and `revision` / `configured`
> are read-only. Destroying it only stops Terraform managing the setting: the
> installation's exposure is left as last written, never reset.
> **`xema_org_setting`** is the organisation's own value of one setting (id and
> import id: the setting key `<namespace>:<name>@<major>`). `value` is a JSON
> scalar, written with `jsonencode`. Destroying it clears the value, so the
> setting reverts to its declaration or default.
> **`xema_credential_binding`** is a sealed LLM provider key with its allow-lists
> (id: the broker's binding id; import with it). `secret_value` is sensitive and
> write-only: it is read from the configuration only and never stored in plan or
> state (needs Terraform 1.11 or later). It is sent on create and when
> `secret_version` changes, so a re-apply never rotates; change both to rotate.
> `llm_provider` is config-only (never read back).
> A changed scope, project, auth type or provider replaces the binding; destroying
> it revokes it, and an already revoked binding destroys cleanly.
> **`xema_credential_default`** points an org's or project's provider at a
> binding (id `org:<provider key>` or `project:<project id>:<provider key>`).
> Destroying it clears the default. **`xema_provider.api_key`** is deprecated:
> enrol keys through these two resources instead.
> **`xema_egress_destinations`** is the installation's egress policy (id
> `installation`; owner-only): `kind` and `grants`, the grants a JSON list passed
> to biome-host unchanged. The server reads and sends the revision, so it is not
> configurable; a concurrent write fails with a clear conflict message. Destroying
> it resets the policy to `public-only`.
> **`xema_biome_install`** manages **org-scoped** installs (`projectId` null);
> `config_json`, `connections` and `resources` are optional and default to `{}`,
> `[]` and `[]`, so `biome_id` alone installs a biome;
> the pinned biome version is service-managed and is not a declarable field, and
> changing `biome_id` replaces the install. The control plane plans the install,
> gives the grant consent the plan asks for when `accept_permissions = true`
> (through the credential's own consent door), and runs the install bound to
> that plan. Unset means false: an install whose plan needs consent is then
> refused before it runs (`CONTROL_PLANE_BIOME_INSTALL_CONSENT_REFUSED`, with its
> stop reason), and the error says to set `accept_permissions = true` when the
> reason names no remedy of its own. A grant
> set that changed since it was planned is never approved unseen; review it and
> apply again. The refusal's `stage` says whether the install ran: `after-run`
> (or the reason `after-run-consent-not-given`) means its installation exists
> but is unconfigured, and the error says to import or remove it; with no stage
> (an older control plane) the outcome is unknown, so check whether the
> installation exists. Reasons name their remedy: `not-authorized` (give the
> credential a role holding `authorization:installation-consent.decide@1`),
> `installation-read-not-authorized` (allow it to read the org's biome
> installations on Biome Host), `not-authenticated` (renew the token),
> `unavailable` (retry), `not-decided-yet` (the consent waits for the release that
> declares what it names; apply again once it is installed), `held-needs-person`
> and `launch-needs-person` (also answered for a deployment guardrail; an
> organization administrator approves it in the console, then apply again),
> `run-root-approver-not-a-member` and `run-root-stopped` (only an organization
> administrator who is a member can approve, in the console), `release-not-accepted` (the registry has not
> accepted a named release; its publisher may have to act), `row-still-held` (set
> `accept_permissions = true` to approve a pending consent; one that waits for a
> declaring release is approvable only once that is installed), and a consent that moved or was
> settled (apply again);
> any other reason is quoted as sent.
> `CONTROL_PLANE_BIOME_INSTALL_CONSENT_REFUSAL_UNMAPPED` (502) is a consent
> refusal control-plane could not map: report it; its stage reads the same way.
> `accept_permissions` acts only when the install is created: changing it on an
> existing install updates nothing. It is intent only: it is never read back, so
> it never reads as drift, an import leaves it unset, and changing it never
> replaces the install. The `xema_biome_install` data source does not expose it.
> **`xema_role`** declares a custom role definition: `slug` (replaces on
> change), `display_name`, optional `description` and `pattern`, a JSON object
> (write it with `jsonencode`) of `{ clauses: [{ actions, where?, except?,
> bound? }] }`. `actions` is one action glob string per clause (`except` is a
> list of globs); permit several actions with several clauses. A guarded-class
> action (such as `authorization:installation-consent.decide@1`) is reached only by a clause
> whose `where` names its access class and whose `bound` is `grantor`. `grants` is retired: the control plane refuses it with 400
> `ROLE_SPEC_FIELD_RETIRED`. Who holds the role is not part of it.
> **`xema_service_consent`** lends an org administrator's consent right to a service principal
> (`principal`) through biome-host-api (`api_base_url`), so pipeline installs settle consent. The API admits
> it only for a person's own user token holding `biome:service-consent.lend@1`; a service or delegation
> token is refused and the API's error is shown. The API has no read, so state is kept as the lend answered
> it and a revocation made elsewhere is not detected. Optional `run_root_approval` (`pipeline`, the default, or
> `person`) says who approves the run root of the installations its pipeline applies; a change lends again in place.
> Destroying it revokes the lend.
> **`xema_authorization_binding`** binds a role definition or a capability to one principal
> (`target_kind`, `definition_id` or `capability`, `principal = { kind, ref }`), with
> optional `scope_ref`, `environment_ref`, `until`, `where` and `except`. Every attribute
> replaces it (destroy, then create: a grant gap). A create never adopts a live binding:
> the 409 names its id; import it. The credential is a person's administrator token, or an
> org service principal's own token (a pipeline, see "A pipeline's service-principal
> token" for the operations it must hold): either may bind or unbind only what its own
> bindings hold and may delegate, and anything else is refused 403. See
> `docs/resources/authorization_binding.md`.
> **`xema_authorization_relationship`** grants one admin-assignable relation (`relation`) to one member, one team or
> the organization's guests (`subject = { kind, ref }`) on one object of the org (`object = { type, id }`), with an
> optional `expires_at`: the grant an org admin makes in the console's Authorization screen. Every attribute
> replaces it. A create adopts a share of the same object, relation and subject, unless `expires_at` would shorten
> it (409 `expiry_shortens_access`); an assignment an admin already made is not adopted (409): import it by assignment
> id. The credential is an org admin's token or an org service principal's own token; a refusal is final. See
> `docs/resources/authorization_relationship.md`.
> **`xema_guardrail`** narrows what roles confer: `effect` (`deny`, `ask`, `cap` or `require`; `cap` is a
> boundary, there is no boundary resource), `applies` (`actions`, optional `principals`, `subject_kind`,
> `environment_ref`), optional `scope_ref`, `parameters` and `until`. Only `parameters` and `until` change in
> place; a new scope, effect or `applies` replaces it. See `docs/resources/guardrail.md`.
> **`xema_service_principal`** creates a machine identity with an OAuth client
> (`client_id`, `token_endpoint`, `client_secret`). `name` (lowercase, digits and
> `-`, at most 40 characters), `display_name` and `description` replace it on any
> change; changing `rotation_trigger` rotates the client secret in place (the old
> one stays valid for `rotation_overlap_seconds`, 30 to 86400, default 300).
> **The client secret is returned by the service once and IS stored in Terraform
> state as a sensitive value, so the state backend is a secret store: encrypt it
> and restrict access to it.** Write the secret straight into your CI secret store
> (for example a `github_actions_secret` or a Key Vault secret resource), not into
> an output. Give a pipeline's principal roles that confer no authority: assigning
> roles needs a person's token (see `xema_authorization_binding`). Import by principal
> id; an imported principal has a null `client_secret`, so rotate to obtain one.
> A create or rotation that returns no secret is an error, never an empty secret.
> The computed `audience` is the one audience the credential is bound to, as the
> service reports it. Request a token with `scope=audience:<audience>`: without
> that scope the token has no audience and the exchange answers 401
> `TOKEN_AUDIENCE_MISSING`. `audience` is null when the service reports none (no
> single audience, or an older service); then do not build the scope from it.
> It is also exposed by `data.xema_service_principal`.
>
> ```sh
> curl -s -X POST "$TOKEN_ENDPOINT" \
>   -d grant_type=client_credentials \
>   -d client_id="$CLIENT_ID" \
>   -d client_secret="$CLIENT_SECRET" \
>   -d scope="audience:$AUDIENCE"   # AUDIENCE = xema_service_principal.<name>.audience
> ```
> **A federated service principal** (`xema_service_principal` with
> `authentication = "federated"`) holds no client secret: `client_id`,
> `client_secret`, `token_endpoint`, `credential_revision` and `audience` stay
> null, nothing secret enters state, and `rotation_trigger` and
> `rotation_overlap_seconds` are refused. `authentication` defaults to
> `client_secret` and never changes in place (a different mode replaces the
> principal), so existing configurations plan no change. The principal acts only
> through `xema_federated_credential` resources: each binds one exact CI issuer
> and subject (no wildcard), plus an `audience` (the exact value the realm declares for this issuer) and 1 to 10 exact `claims` that pin the
> caller. The issuer must be trusted in the realm's deployment configuration, and
> the pipeline requests its OIDC token for the credential's `audience`. Import a credential by `<service_principal_id>/<credential_id>`;
> destroy withdraws it. See `docs/resources/federated_credential.md`.
>
> ```hcl
> resource "xema_service_principal" "deploy" {
>   name           = "deploy"
>   display_name   = "Deploy pipeline"
>   authentication = "federated"
> }
>
> # GitHub Actions
> resource "xema_federated_credential" "github_prod" {
>   service_principal_id = xema_service_principal.deploy.id
>   issuer               = "https://token.actions.githubusercontent.com"
>   subject              = "repo:acme/billing:environment:prod"
>   audience             = "xema-store-publish" # the workflow requests its OIDC token for this audience
>   claims = {
>     repository_id       = "<repo id>"
>     repository_owner_id = "<owner id>"
>   }
> }
>
> # Entra managed identity: the subject is the identity's object id
> resource "xema_federated_credential" "entra_mi" {
>   service_principal_id = xema_service_principal.deploy.id
>   issuer               = "https://login.microsoftonline.com/<tenant>/v2.0"
>   subject              = "<managed identity object id>"
>   audience             = "<entra audience the realm declares>" # the value Entra puts in aud
>   claims               = { oid = "<managed identity object id>" }
> }
> ```
> **`xema_space`** updates `classification` in place; changing `ref`,
> `display_name`, or `labels` forces replacement (the owning service's update is
> classification-only).

> **Note on `xema_provider.api_key`:** the API key is write-only — the control
> plane never returns it on read, so it is not drift-detected. It enrols the
> key as the organisation's default credential for the provider's endpoint; the
> platform seals it and never stores it on the provider.

Every kind also has a matching **data source** (`data.xema_<kind>`) for
read-by-id lookups: the `id` is the only input and every spec field is exposed
as a computed attribute.

### Breaking changes in v0.6.0

`xema_grant` and `data.xema_grant` are removed. Declare a `xema_role` with the
capability in its `pattern` and assign it with `xema_authorization_binding`. Before
upgrading, run `terraform state rm` on every `xema_grant` resource and
`data.xema_grant` address, or the new provider cannot read the old state.

`xema_service_principal` needs a person's org-admin token: a service token is
refused. A principal still `REVOKING` keeps its name, so re-creating the same
name right after a destroy can conflict until revocation finishes.

### Breaking changes in v1.0.0

`xema_role_assignment` (resource and data source) and `xema_standing_grant` are removed. Both are now an
`xema_authorization_binding`. Upgrade before `terraform plan` with the new provider, or the plan fails on the old
resource types.

- **`xema_role_assignment`** moves without destroying the binding (Terraform 1.8 or later, which moves state between
  resource types): replace the resource block by an `xema_authorization_binding` and add
  `moved { from = xema_role_assignment.x  to = xema_authorization_binding.x }`. The binding id is kept and no API
  call is made. A service principal is `principal = { kind = "subject", ref = "service-principal:<id>" }`. See
  `examples/main.tf`.
- **`xema_standing_grant`** has no `moved {}` path (its binding has a different id). Take the binding over without
  revoking it: find its id in the console's bindings list (provenance "grant"), then
  ```hcl
  removed {
    from = xema_standing_grant.x
    lifecycle {
      destroy = false
    }
  }

  import {
    to = xema_authorization_binding.x
    id = "<binding id>"
  }
  ```
  and declare the matching `xema_authorization_binding.x`. Without `removed`, a plan that drops the resource would
  revoke the grant.

### Distribution locks are not a provider concern

The provider publishes no distribution lock.
A lock is the sealed artifact `xema edition seal` produces.

## Installing from a release

Tagging `vX.Y.Z` runs `.github/workflows/release.yml` (goreleaser) and attaches
to the GitHub release: `terraform-provider-xema_<ver>_<os>_<arch>.zip` for
linux and darwin on amd64 and arm64, `terraform-provider-xema_<ver>_SHA256SUMS`,
and `terraform-provider-xema_<ver>_manifest.json`.

**Not signed.** There is no public Terraform Registry listing and no GPG key,
so goreleaser's usual GPG signature of `SHA256SUMS` is left out. Integrity is
the committed `.terraform.lock.hcl`, whose hashes Terraform checks on every
`init`. There is exactly one install mechanism: a filesystem mirror.

`SHA256SUMS` is published next to the zips, so it guards transport only, not
the origin. The trust anchor is the first `terraform providers lock` (step 3),
reviewed when the lock file is committed.

1. Download the release zips and `SHA256SUMS`, verify them once with
   `sha256sum -c`, and lay them out as a mirror, using the committed script
   (it also writes the CLI config in step 2):

   ```bash
   tooling/install-from-release.sh X.Y.Z /opt/xema-mirror
   ```

   The result is `/opt/xema-mirror/registry.terraform.io/xema-dev/xema/terraform-provider-xema_X.Y.Z_<os>_<arch>.zip`
   (Terraform's packed filesystem-mirror layout).

2. Commit a CLI config with a `filesystem_mirror` for this source only and
   `direct` for everything else (the script writes it to
   `/opt/xema-mirror/terraform.rc`), and point Terraform at it:

   ```hcl
   provider_installation {
     filesystem_mirror {
       path    = "/opt/xema-mirror"
       include = ["registry.terraform.io/xema-dev/xema"]
     }
     direct {
       exclude = ["registry.terraform.io/xema-dev/xema"]
     }
   }
   ```

   ```bash
   export TF_CLI_CONFIG_FILE=/opt/xema-mirror/terraform.rc
   ```

3. Pin the version in `required_providers` (`version = "= X.Y.Z"`), record the
   hashes for every platform that will run the configuration, and commit the
   lock file:

   ```bash
   terraform providers lock -fs-mirror=/opt/xema-mirror \
     -platform=linux_amd64 -platform=linux_arm64 -platform=darwin_arm64
   ```

   After that, `terraform init` fails if the installed package does not match
   the pinned hashes.

## Development

```bash
go build ./...   # compile
go vet ./...     # vet
gofmt -l .       # format check (must be empty)
go test ./...    # unit tests
```

## License

Apache License 2.0 — see [LICENSE](LICENSE).
