# Changelog

## v1.4.0

- `endpoint` and `api_base_url` (and their environment variables) that are plain http outside loopback now warn that the token travels unencrypted. The next major version refuses them. The federated mode refuses such an `api_base_url` as before.
- A redirect from https to plain http is refused. A token request (client credentials, refresh login, federation, GitHub OIDC) follows a redirect only to the same host over https. A refused redirect is shown without its query.
- `xema_org_runtime_boot_image`: when `built_at` is not the imported image's build, the error names the variant's current `built_at`, and `create_before_destroy` for a move to another build.
- `xema_execution_target`: a place that reads `revoked` is final: it stays in state, plans change nothing on it, and destroying it sends nothing. A create of a taken slug fails; a place the service does not list is an error, and so is a provider speaking for another organization (new computed `org_id`).
- `xema_execution_target` and `xema_runner_enrollment`: a 403 or 404 says what it means for a machine login (which can create, change or destroy a place only on a Xema that allows it), and a 503 `MACHINE_LOGIN_CREATOR_UNREAD` is retried.
- `xema_runner_enrollment`: list values are checked at plan, a taken name says an earlier create may hold it, and recording the unconfirmed settings of an imported runner warns.
- New resource and data source `xema_execution_target`: a place to run of an organization, through the gateway (needs `api_base_url`). Destroy retires the place and is refused, with the list, while anything uses it. Needs a biome-host-api that serves the retire route.
- New resource `xema_runner_enrollment`: a runner of a place, for an organization or (a person only) for the platform. The one-time pairing code never reaches Terraform; destroy drains the runner and waits for its revocation.
- New resources `xema_org_runtime_image`, `xema_org_runtime_boot_image` and `xema_process_org_image`, and the data source `xema_workspace_image_variant`: an organization's own worker images, the images its processes boot, and which one a process runs.

## v1.3.2

- `xema_biome_install`: a refused consent with the reason `launch-needs-person`, `run-root-approver-not-a-member` or `run-root-stopped` says what to do; the advice for `held-needs-person` and `release-not-accepted` is corrected.

## v1.3.1

- `xema_biome_install`: a refused consent with the reason `held-needs-person` or `release-not-accepted` says what to do.

- `xema_connection`: a plan that would create a `user` or `project` connection is refused, and so is a change that would replace an imported one, before it is deleted.

- A create whose following read fails keeps the new object in the state (Terraform marks it tainted) instead of leaving it untracked, where the next apply made a second one. The next apply then deletes and recreates that object; `terraform untaint` avoids it. Directory bindings, guardrails, biome installs and spaces are not saved early, since their create can answer with an existing object and applying again converges.

- `xema_connection`: a connection with `scope_tier = "project"` that answers 404 is treated like a person's own: a refresh keeps it in the state with a warning and a destroy fails, because a caller who may not read it gets the same answer as for one that does not exist.

## v1.3.0

- `xema_biome_install`: a refused consent with the reason `not-decided-yet` no longer says to set `accept_permissions = true`: the consent waits for the release that declares what it names. `row-still-held` now states both cases: set `accept_permissions = true` (unless it already is) to approve a pending consent, or apply again once the declaring release is installed.

- `xema_directory_binding` (resource and data source) gains `member_claim.sources[].biome_roles`, an optional set of `{ biome, role }`: the biome roles a source grants, sent as `biomeRoles` and read back. Absent grants none and sends nothing; an empty set is refused at plan time (it would read back absent). `biome` and `role` must be non-empty and contain no `:` (the server reads `<biome>:<role>` as a named role and judges the rest). Needs an identity-api and a control plane that accept `biomeRoles`: set it only after both are live on the target (an older control plane drops the field: the apply fails with an inconsistent result, no biome role is granted and the rest of the binding is still written). A role its biome does not list as `directoryAssignable` grants nothing although the apply succeeds. With the membership gate on (the default on create), invited or administrator-added members who hold a source are taken over as directory members at sign-in and get its biome roles; only if the gate was switched off outside Terraform do they need the role mapping on.

- `xema_directory_binding` no longer refuses `org_role` on some sources but not all at plan time: identity-api accepts it. With role mapping and the membership gate on, a person who holds only sources without `org_role` is decided as `org_member`, so an invited admin is lowered to member at sign-in (an owner set by hand is exempt).

- `xema_connection`: a connection with `scope_tier = "user"` that answers 404 is no longer dropped from the state. Only its owner can see it, so it may still exist: a refresh keeps it with a warning, and a destroy fails and says how its owner deletes it. An `org` connection that answers 404 is still treated as gone.

- `xema_authorization_relationship`: a create over a share (or a guest default) of the same object, relation and subject adopts it (destroy then also ends the sharer's access), and one whose `expires_at` would end that access sooner is refused 409 `expiry_shortens_access`, without a retry; the error says to end or change the share first. The docs said a standing share was never adopted. Needs the control plane and authorization-api that serve share adoption.

- `terraform apply` right after an uninstall no longer fails on `503 AUTHORITY_PROJECTION_BEHIND` (the organisation's bindings are still being re-derived): the request is sent again, after the answer's `Retry-After` or a short backoff, for at most five minutes per request. If it is still refused, the error names the code and the time waited. No other 503 is retried.

- When the control plane saves a resource but refuses to put it in effect, `terraform apply` now shows a "Saved but refused" warning with the refusal's code and message, on create and on update. The resource is kept in state and the apply does not fail. A server that sends no refusal behaves as before.

- New credential mode `refresh_token` for a person's login (`refresh_token`, `refresh_client_id`, `refresh_token_endpoint`): every request takes an access token that is exchanged before it expires, so a biome install longer than the token life completes. A refused exchange is an error asking for a new login. A static `token` is still never renewed.

## v1.2.0

- Behaviour change: `token_endpoint`, `api_base_url` (in federated mode) and the GitHub OIDC request URL (`ACTIONS_ID_TOKEN_REQUEST_URL`) must now be `https`, except loopback hosts (`localhost`, `127.0.0.1`, `::1`). An `http` URL is refused at configure, because the credential sent to it would travel unencrypted.

- `xema_directory_binding`: an `APP_ROLE` source whose `id` equals its `value` is refused at plan time (`an APP_ROLE id equal to its value is redundant; omit id`), since it was read back as absent and drifted.

- `xema_directory_binding`: an `APP_ROLE` source can be declared by `value` alone, `member_claim.sources[].id` being optional for it (still required for `GROUP`). An unset id is not sent, and the id identity-api answers for a value-only role (its value) is read back as absent, so there is no drift. A value-only role needs identity-api with this change live on the target: an older identity-api refuses a role without an id, so roll out identity-api (readers) before applying (writers). The control plane does not accept a source without an id yet, so such a configuration cannot be applied until it does.

- Federated mode, with no stored secret: set `service_principal_id`, `realm` and `oidc_audience` (`XEMA_SERVICE_PRINCIPAL_ID`, `XEMA_REALM`, `XEMA_OIDC_AUDIENCE`) and `api_base_url`. The provider takes the CI platform's OIDC token (GitHub Actions `ACTIONS_ID_TOKEN_REQUEST_URL` and `ACTIONS_ID_TOKEN_REQUEST_TOKEN`, else the file named by `XEMA_OIDC_TOKEN_FILE`), exchanges it at identity-api `/service-principal-federation/token` for a service token, and exchanges a fresh one before it expires. It is the third credential mode: exactly one of static token, client_credentials or federated applies.

## v1.1.0

- The provider authenticates in exactly one mode, each by its complete set of inputs: a static `token` / `XEMA_TOKEN`, or client_credentials with the new `client_id`, `client_secret` (sensitive) and `token_endpoint` attributes (`XEMA_CLIENT_ID`, `XEMA_CLIENT_SECRET`, `XEMA_TOKEN_ENDPOINT`). client_credentials requests scope `audience:platform` and mints a new token before the current one expires, so a long apply no longer outlives its token. No mode, a partial set or several modes is a configuration error naming the variables. A configuration that sets only `token` is unchanged.

## v1.0.0

- Deprecation: the `xema_role_assignment` state mover (`moved {}` onto `xema_authorization_binding`) is kept through v1.x and removed in v2.0.0. Apply on v1.x before upgrading to v2.0.0.

- **Breaking:** `xema_role_assignment` (resource and data source) and `xema_standing_grant` are removed; both are now an `xema_authorization_binding`. This is a major version so `~> 0.14` does not pick it up.
  - `xema_role_assignment`: add `moved { from = xema_role_assignment.x  to = xema_authorization_binding.x }` and replace the resource block by an `xema_authorization_binding` (a service principal is `principal = { kind = "subject", ref = "service-principal:<id>" }`). The binding id is kept and no API call is made. The `moved {}` between resource types needs Terraform 1.8 or later.
  - `xema_standing_grant`: no `moved {}` (the binding's id differs from the grant's). Add `removed { from = xema_standing_grant.x  lifecycle { destroy = false } }` so the grant is not revoked, and `import { to = xema_authorization_binding.x  id = "<binding id>" }` with the binding id from the console's bindings list (provenance "grant").
  - The `api_base_url` setting is now needed only by `xema_installation_binding` and `xema_service_consent`.

- Docs: the provider `endpoint` is the gateway URL `https://api.<installation-domain>/api/control-plane-api` (dev: `https://api.dev.xema.dev/api/control-plane-api`; the provider appends `/control-plane/...` itself), and a pipeline's client-credentials token must request `scope=audience:platform`, else every call is refused with 401. README and `examples/main.tf` updated.
- `xema_authorization_binding` and `xema_role_assignment` docs and descriptions name a service principal as `service-principal:<id>` (was `service:<id>`, which the server reads back as `service-principal:<id>`, an inconsistent result after apply). A plan warns when `principal = { kind = "subject", ref = "service:<uuid>" }` is configured. Patch.
- XEMA-13210: `xema_org` gains optional `owner = { email }`, the org's first owner, a person by email, sent only on create. An existing verified account becomes the owner; a new address gets an owner invitation and a set-password mail; a platform_owner claim never confers org membership. When the invitation mail was not sent (the create answer's delivery outcome is not `SENT`), the apply succeeds with a warning naming the outcome and reason (never the address) and that an org administrator must re-deliver the invitation. `owner` is create-only: changing or removing it later never replaces the org and is never sent (the control plane refuses it on update with `ORG_OWNER_CREATE_ONLY`); a warning is shown and the configured value is kept in state. It is not read back (an import leaves it null). Needs the control-plane release that accepts `owner` on org create.
- `xema_directory_binding` refuses at plan time what identity-api refuses at apply (`DIRECTORY_SOURCES_INVALID`), naming the source: a `GROUP` source with a `value`, an `APP_ROLE` source without one, `org_role` set on some sources but not all, and a repeated source id or claim value. `value = ""` and `org_role = ""` are refused too (they were sent as absent and read back null, an inconsistent result after apply).
- **Breaking:** `xema_directory_binding` (resource and data source) models `member_claim.sources`, a set of `{ id, value?, org_role? }`, in place of `member_claim.values` and `role_map`, which are removed: each claim value becomes one source carrying its own `org_role` (a `GROUP` source's `id` is the group's object id and takes no `value`; an `APP_ROLE` source sets `value`). It is a set because identity-api answers the sources sorted by id. Rewrite the configuration, for example `values = ["g1"]` with `role_map = [{ value = "g1", org_role = "org_admin" }]` becomes `sources = [{ id = "g1", org_role = "org_admin" }]`; a plan then shows one in-place update. Needs the control-plane release that accepts `memberClaim.sources`.
- `xema_service_consent` gains optional `run_root_approval` (`pipeline` or `person`). Defaults to `pipeline`: the lend approves the run root of the installations the principal's pipeline applies, accountable to the lending administrator; `person`: the org's policy is that a person approves. Sent as `runRootApproval` in the lend body (always, the default being `pipeline`: a lend replaces the previous one, so removing the attribute after `person` plans a change back; upgrading plans one in-place re-lend for an existing consent) and read back; a change updates the lend in place, never a replace. Needs the biome-host release that accepts the field: an older server drops it, so a configured value its answer does not state is an apply error, never recorded as in force.
- `xema_authorization_binding` binds an installed biome's role by its name: `target_kind = "named"` with `role_name = "<domain>:<role>"` (for example `field-reporting:finance-manager`), so no role definition id is copied. The name is resolved live: the binding grants nothing while the biome is uninstalled and grants again on a reinstall. A plan that creates such a binding asks the control plane's resolvable check (`POST /control-plane/resources/authorization-binding/resolvable`) and fails on `role_name` with `ROLE_NAME_UNRESOLVED`, naming the biome and the role, when no installed biome offers it. The `xema_authorization_binding` data source reads `role_name`. Needs the control-plane release with the resolvable check and named role bindings.
- New `xema_authorization_relationship` data source: reads one relationship by its assignment `id`, so every managed resource kind has its read-by-id data source.
- `xema_project` gains `managed_key` (`<namespace>:<id>`), so an org declares a service-managed project in Terraform. The control plane creates it as the workload project-registry requires, presenting the caller's context, and seeds no person as its member. The create is get-or-create on the key: a project that already holds it is adopted with a warning and its name and description are set to the configuration. A new computed `adopted` records it (an import counts as adopted): destroy of an adopted project only removes it from state, with a warning naming the project and key, and never deletes it; a project the resource created is deleted as before. State written before `adopted` reads as created. Setting or changing the key replaces the project; the key is read back on read and import.
- New `xema_authorization_relationship` resource: one admin-assignable relation granted to one member, one team or the organization's guests (`subject = { kind, ref }`) on one object of the org (`object = { type, id }`, `relation`, optional `expires_at`), over the control-plane `authorization-relationship` kind; the same grant an org admin makes in the console's Authorization screen. Every attribute replaces the assignment. Import by assignment id, so a grant made in the console moves under Terraform; a create that would adopt a standing assignment fails with the import hint. A refusal (403, 404, 409, 422) is final and shown with its code. Needs the control-plane release that serves the kind.
- XEMA-9599: `xema_service_principal` gains `authentication` (`client_secret`, the default, or `federated`; it replaces the principal on change). A federated principal holds no client id, secret, token endpoint or revision, and refuses `rotation_trigger` and `rotation_overlap_seconds`. New `xema_federated_credential` resource binds one exact CI issuer and subject, with a required `audience` (the exact audience the realm declares for the issuer) and required `claims` (1 to 10 exact claims) (GitHub Actions, Entra managed identity) to a federated principal over the control plane's federated-credentials sub-resource; import by `<service_principal_id>/<credential_id>`, destroy withdraws. Needs the control-plane release with federated principals.
- XEMA-13559: new `xema_installation_binding` resource: an Installation Owner or Installation Admin binding of a person (`role`, `subject = "user:<id>"`, optional `until`), over the authorization-api installation-binding door (`GET`/`PUT /platform/installation-bindings`, `POST .../unbind`; import by `<role>/<subject>`). It needs `api_base_url`, sends no org header and works without `org`; the provider token must be an Installation Owner's own user token. A bind that already stands with the same terms is adopted with a warning; destroy unbinds; the door's refusal to unbind the last durable Owner is shown with the way out (bind another Owner first). Every attribute replaces the binding.
- XEMA-13917: `xema_biome_install` `config_json`, `connections` and `resources` are now optional and default to `{}`, `[]` and `[]` (were required), so `biome_id` alone installs a biome; a server read-back of an absent or empty value shows no diff. The example and README show the `biome:install@1` role clause with `where = { access = ["admin"] }`, which the action needs (else `400 BINDING_RESOLVES_TO_NOTHING`).
- XEMA-12327: new `xema_standing_grant` resource (create, read, revoke on destroy, import by grant id) over the authorization-api org-admin grant routes (`orgAdmin.grant.createStanding`, `orgAdmin.grant.revoke`), and new `xema_service_consent` resource (lend and revoke an org administrator's consent right to a service principal, `serviceConsent.lend` and `serviceConsent.revoke`; the API has no read). Both go through the new optional provider attribute `api_base_url` (env `XEMA_API_BASE_URL`), the gateway base URL joined as the `xema` CLI joins it, and refuse without it. The API's refusal (a service or delegation token, a missing capability) is shown as sent.
- XEMA-12139: new `xema_connector_credential_binding` resource: a credential binding for a connector (`connector`, `credential_kind`, `credential_fields`, write-only `secret_fields` with `secret_version`), so `xema_connection` can be created from Terraform alone. The accepted kinds and keys come from the connector's declared schema (the server's 422); the provider hard-codes none. A change of `secret_version` rotates in place with the same id. Needs the control-plane release with connection-kind bindings (XEMA-12140).
- XEMA-11489: new `xema_guardrail` resource and data source over the control-plane `guardrail`
  kind. A boundary is `effect = "cap"` (no separate boundary resource). `effect` is one of
  `deny`, `ask`, `cap`, `require`; `applies` takes `actions`, `principals`, `subject_kind` and
  `environment_ref`. A change of `scope_ref`, `effect` or `applies` replaces the guardrail;
  `parameters` and `until` change in place. Only guardrails the organization set are managed.
- XEMA-12128: `xema_role_assignment` refuses `principal.kind = "service"` at plan time (use `xema_authorization_binding` with `kind = "subject"`, `ref = "service:<principalId>"`); docs name the service-principal form; a control-plane error with a code but no message now shows the raw response body.
- XEMA-11966: new `xema_authorization_binding` resource and data source: a role or a
  capability bound to a principal, with `scope_ref`, `environment_ref`, `until`, `where`
  and `except`. Every field replaces the binding (it has no update, so a replace leaves a
  grant gap). A create that would adopt a live binding fails with a 409 naming its id and
  the `terraform import` command. `where` keeps the declared form while the door's
  normalised form is unchanged (`where_normalized`) and shows an out-of-band change.
  `xema_role_assignment` is deprecated, retired in the next major provider release after
  the `moved {}` path has shipped: `moved { from = xema_role_assignment.x to =
  xema_authorization_binding.x }` keeps the binding id.
- XEMA-11489: **Breaking:** `xema_role` and `xema_role_assignment` follow the
  control plane's move to authorization-api role definitions and bindings, which
  refuses the old fields (400 `ROLE_SPEC_FIELD_RETIRED` and
  `ROLE_ASSIGNMENT_SPEC_FIELD_RETIRED`).
  - `xema_role`: `grants` is removed; the required `pattern` (a JSON object,
    `{ clauses: [{ actions, where?, except?, bound? }] }`, write it with
    `jsonencode`) replaces it. The `xema_role` data source exposes `pattern`
    instead of `grants`. `slug` still replaces the resource.
  - `xema_role_assignment`: `role_id`, `subject_kind` and `subject_ref` are
    removed. Use `definition_id` (the `xema_role` id), `principal = { kind, ref }`
    and the optional `scope_ref`, `environment_ref` and `until`. A binding has no
    update, so any change replaces it; the id is now the binding id.
  - Upgrade: state for old roles and assignments reads as gone. Run
    `terraform state rm` on each `xema_role` and `xema_role_assignment`, then
    re-create them from the new configuration (or `terraform import` them by id).
    The `xema_role` and `xema_role_assignment` schemas also changed, so rewrite
    the configuration before `plan`.
- XEMA-11420: `xema_role_assignment.subject_kind` accepts `team` and no longer
  accepts `group`, following authorization-api's SubjectKind (XEMA-10246 renamed
  Group to Team; the server refuses `group` with 422 RESOURCE_SPEC_INVALID, so a
  `group` assignment never worked). Breaking for a configuration that names
  `group`: write `team`.
- XEMA-10608: `xema_service_principal` (resource and data source) exports the
  computed `audience`, the one audience the client credential is bound to, as
  the service reports it (create, read, rotation). Request tokens with
  `scope=audience:<audience>`. It is null when the service reports none (or is
  older). Needs no new server version; an older service leaves it null.
- Raises terraform-plugin-framework to 1.19.0 (write-only attributes) and the
  Go directive to 1.25.0.
- XEMA-10065: `xema_org_setting`, `xema_credential_binding`,
  `xema_credential_default` and `xema_egress_destinations`, each with a data
  source. `xema_credential_binding.secret_value` is a sensitive write-only
  attribute (never in plan or state; needs Terraform 1.11 or later), sent only on
  create and when `secret_version` changes. Needs control-plane
  with these resource kinds (xema-base XEMA-10065).
- XEMA-10065: `xema_connection` (a gateway connection bound to an existing
  `xema_credential_binding` by `credential_binding_id`; import by id only).
- `xema_provider.api_key` is deprecated: it retires once keys are enrolled
  through `xema_credential_binding` + `xema_credential_default`. It is not
  removed yet.
- **Breaking:** `xema_grant` and `data.xema_grant` are removed. Declare a
  `xema_role` with the grants and a `xema_role_assignment` instead. Before you
  upgrade, run `terraform state rm` on every `xema_grant` and
  `data.xema_grant` address (README, "Breaking changes in v0.6.0").
- `xema_service_principal`: an OAuth client for a CI pipeline (`client_id`,
  `client_secret`, `token_endpoint`). The service returns the secret once, on
  create and on each in-place rotation (`rotation_trigger`); Terraform keeps it
  in state, so the state backend holds a secret. Applying it needs a person's
  org-admin token; a service token is refused. Needs control-plane with the
  service-principal resource kind (xema-base opus-9599b).
- `xema_biome_install` gains `accept_permissions`, and its consent and spec
  refusals are explained. Requires control-plane with the biome-install consent
  sequence (xema-base x9540-u2b/u2c). Publish this release only after that is
  deployed.
- `xema_biome_install.biome_id` now plans a replacement.
- `xema_biome_install` explains a consent refusal by its closed `reason` and
  typed `stage`: `after-run` (or `after-run-consent-not-given`) says the
  installation exists unconfigured and to import or remove it; no stage says
  the outcome is unknown, never that nothing ran. `not-authorized`,
  `installation-read-not-authorized`, `not-authenticated`, `unavailable` and
  the moved or settled reasons name their own remedy; others are quoted as
  sent. `CONTROL_PLANE_BIOME_INSTALL_CONSENT_REFUSAL_UNMAPPED` (502) asks to
  report it and follows the same stage rule. Needs xema-base x9540-polish and
  x9540-decide-reasons.
