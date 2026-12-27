terraform {
  required_providers {
    xema = {
      source = "xema-dev/xema"
    }
  }
}

# Endpoint / org / token may also be supplied via the
# XEMA_ENDPOINT / XEMA_ORG / XEMA_TOKEN environment variables.
provider "xema" {
  endpoint = "https://api.dev.xema.dev/api/control-plane-api"
  org      = "org_123"
  token    = var.xema_token
}

variable "xema_token" {
  type      = string
  sensitive = true
}

resource "xema_project" "demo" {
  name        = "demo"
  description = "A project provisioned as code."
}

resource "xema_provider" "openai" {
  name     = "OpenAI"
  slug     = "openai"
  api_type = "openai"
  base_url = "https://api.openai.com/v1"
  api_key  = var.xema_token # use a dedicated secret in real usage
}

resource "xema_model" "gpt4o" {
  provider_id    = xema_provider.openai.id
  model_id       = "gpt-4o"
  display_name   = "GPT-4o"
  context_window = 128000
}

resource "xema_model" "gpt4o_mini" {
  provider_id    = xema_provider.openai.id
  model_id       = "gpt-4o-mini"
  display_name   = "GPT-4o mini"
  context_window = 128000
}

# A model strategy is a named container of rules; it holds nothing else. Bind it
# to a project and its rules apply to that project. The rules are the strategy's
# `rules` set, replaced as a whole on every apply (`rules = []` for none).
# `target_model_id` is the registry model record id (LlmModel.id). A selector
# needs at least one dimension; here the lane decides.
resource "xema_model_strategy" "house" {
  slug         = "house"
  display_name = "House strategy"

  rules = [
    {
      target_model_id         = xema_model.gpt4o.id
      target_reasoning_effort = "high"
      priority                = 20
      selector = {
        model_lane = "standard"
      }
    },
  ]
}

# An org-level rule (no strategy): most-specific match wins.
resource "xema_model_resolution_rule" "by_project" {
  target_model_id = xema_model.gpt4o_mini.id
  priority        = 10

  selector = {
    project = xema_project.demo.id
    stage   = "review"
  }
}

# The organization default model: used when nothing more specific applies.
# Never substituted; unset, an unresolved invocation fails MODEL_NOT_CONFIGURED.
resource "xema_org_model_default" "this" {
  model_id = xema_model.gpt4o_mini.id
}

# The organization's external directory binding: members are the holders of the
# claim sources, and each source may grant an org role, biome roles or neither.
# The membership gate and, because a source has an org_role, the role mapping
# are on for this binding. So a person who holds only the second source is
# decided as org_member: an invited admin in that group is lowered to member at
# sign-in (an owner set by hand is exempt).
resource "xema_directory_binding" "this" {
  provider_ref          = "entra:00000000-0000-0000-0000-000000000000"
  application_client_id = "11111111-1111-1111-1111-111111111111"

  member_claim = {
    kind = "GROUP"
    sources = [
      { id = "22222222-2222-2222-2222-222222222222", org_role = "org_member" },
      { id = "33333333-3333-3333-3333-333333333333", biome_roles = [{ biome = "field-reporting", role = "sales-rep" }] },
    ]
  }
}

# The installation's public exposure (installation owner only). Destroying it
# leaves the installation setting as last written.
resource "xema_public_exposure" "this" {
  entries = [
    {
      host        = "api.example.com"
      path_prefix = "/api"
      select      = { kind = "all", deny = ["/billing/**"] }
    },
    {
      host         = "example.com"
      path_prefix  = "/api"
      select       = { kind = "globs", allow = ["/users/*"] }
      cors_origins = ["https://app.example.com"]
    },
  ]
}

# A custom org role: a definition whose pattern says what it permits.
resource "xema_role" "kb_editor" {
  slug         = "kb-editor"
  display_name = "Knowledge Base Editor"
  description  = "Can edit knowledge-base deliverables."
  pattern = jsonencode({
    clauses = [{ actions = "deliverable:edit@1" }]
  })
}

# A custom role whose pattern allows the consent-decide action, so a pipeline's
# service identity can approve the permissions a biome install asks for.
# Consent-decide is a guarded (manage-permissions) action: its clause must name
# that access and be bound to the grantor, or the binding resolves to nothing
# (400 BINDING_RESOLVES_TO_NOTHING).
resource "xema_role" "consent_decider" {
  slug         = "installation-consent-decider"
  display_name = "Installation consent decider"
  description  = "May decide installation permission consent for this org."
  pattern = jsonencode({
    clauses = [{
      actions = "authorization:installation-consent.decide@1"
      where   = { access = ["manage-permissions"] }
      bound   = "grantor"
    }]
  })
}

# A custom role whose pattern allows the biome install. `biome:install@1` is an
# admin-access action, so its clause carries where = { access = ["admin"] };
# without it the role is refused with 400 BINDING_RESOLVES_TO_NOTHING.
resource "xema_role" "biome_installer" {
  slug         = "biome-installer"
  display_name = "Biome installer"
  description  = "May install biomes in this org."
  pattern = jsonencode({
    clauses = [{ actions = "biome:install@1", where = { access = ["admin"] } }]
  })
}

variable "pipeline_principal_id" {
  type        = string
  description = "Principal id of the pipeline's service identity."
}

# The pipeline's service identity holds that role. Apply this with a credential
# that may confer the role (an org admin's). A service principal is a subject
# with the ref `service-principal:<id>`.
resource "xema_authorization_binding" "pipeline_consent_decider" {
  definition_id = xema_role.consent_decider.id
  principal = {
    kind = "subject"
    ref  = "service-principal:${var.pipeline_principal_id}"
  }
}

# The pipeline's service identity may install biomes. Same rule as above.
resource "xema_authorization_binding" "pipeline_biome_installer" {
  definition_id = xema_role.biome_installer.id
  principal = {
    kind = "subject"
    ref  = "service-principal:${var.pipeline_principal_id}"
  }
}

# A configuration that still declares `xema_role_assignment.pipeline_biome_installer`
# moves its state here without destroying the binding (Terraform 1.8 or later);
# the binding id is kept. Remove the old resource block, add this one:
moved {
  from = xema_role_assignment.pipeline_biome_installer
  to   = xema_authorization_binding.pipeline_biome_installer
}

# A pipeline's service principal. The client secret is returned once and is
# stored in Terraform state as a sensitive value: keep the state backend
# encrypted and access-restricted, and write the secret straight into the CI
# secret store (a github_actions_secret or Key Vault secret resource), never
# into an output. Bump rotation_trigger to rotate the secret in place.
#
# To get a token, POST to token_endpoint with grant_type=client_credentials,
# client_id, client_secret and scope="audience:<audience>", where <audience> is
# xema_service_principal.pipeline.audience. Without that scope the token has no
# audience and the exchange answers 401 TOKEN_AUDIENCE_MISSING. audience can be
# null (the service reports none): then do not build the scope from it.
# The client-credentials token must request `scope=audience:platform` (the
# control plane's audience), else every call is refused with 401.
resource "xema_service_principal" "pipeline" {
  name             = "ci-pipeline"
  display_name     = "CI pipeline"
  rotation_trigger = "2026-11"
}

# An organization. Create/update/delete is an installation operation and
# requires a platform-admin token (org admins read their own org via the data source).
resource "xema_org" "acme" {
  name         = "acme-corp"
  display_name = "Acme Corporation"
  domain       = "acme.example.com"
  metadata     = jsonencode({ tier = "enterprise" })
}

# A reusable deliverable spec (document template).
resource "xema_deliverable_spec" "adr" {
  slug     = "architecture-decision-record"
  version  = "1.0.0"
  title    = "Architecture Decision Record"
  kind     = "DOCUMENT_TEMPLATE"
  category = "architecture"
  tags     = ["adr", "architecture"]
  content  = "# {{title}}\n\n## Context\n\n## Decision\n\n## Consequences\n"
}

# An org-scoped biome installation (projectId null; version is service-managed).
# accept_permissions consents to the grant set the install plan shows; unset, an
# install whose plan needs consent is refused before it runs. It acts only when
# the install is created. Run from a pipeline, the provider's token can be the
# pipeline's own service-principal token (with `org` set): that service must
# hold `biome:install@1` in the org to be admitted at all (the biome_installer
# role above: the clause needs where = { access = ["admin"] }), and the
# consent-decide role assigned above to give consent.
# config_json, connections and resources are optional and default to {} [] [].
resource "xema_biome_install" "slack" {
  biome_id           = "slack-connector"
  config_json        = jsonencode({ defaultChannel = "#general" })
  connections        = jsonencode([{ adapterKind = "chat", orgConnectionId = "oi_123" }])
  resources          = jsonencode([{ adapterKind = "chat", selector = { team = "platform" } }])
  accept_permissions = true
}

# The minimal install: biome_id and accept_permissions only. config_json,
# connections and resources default to {} [] [].
resource "xema_biome_install" "minimal" {
  biome_id           = "docs-connector"
  accept_permissions = true
}

# An org portal (an org-scoped app). Opaque blobs are normalized JSON.
resource "xema_portal" "ops" {
  slug              = "ops"
  display_name      = "Operations"
  default_zone      = "default"
  branding          = jsonencode({ primaryColor = "#0A66C2" })
  lockfile          = jsonencode({ kernel = "1.0.0" })
  installed_biomes  = jsonencode([])
  capability_policy = jsonencode([])
}

data "xema_project" "lookup" {
  id = xema_project.demo.id
}

# A service-managed project is resolved by its managed key instead of an id.
data "xema_project" "by_key" {
  managed_key = "forge:gim"
}

output "demo_project_name" {
  value = data.xema_project.lookup.name
}

# An org setting: the value is a JSON scalar (here an ISO-8601 duration string).
resource "xema_org_setting" "example" {
  key   = "example:session-timeout@1"
  value = jsonencode("PT30M")
}

# A credential binding: the sealed key for one LLM provider endpoint. The secret
# is sent on create and when secret_version changes; bump both to rotate it.
resource "xema_credential_binding" "openai" {
  scope_tier = "org"
  auth_type  = "bearer"
  llm_provider = {
    slug     = "openai"
    base_url = "https://api.openai.com/v1"
  }
  allowed_capabilities = ["llm.invoke"]
  allowed_actions      = ["invoke"]
  allowed_resources    = ["*"]
  secret_value         = var.openai_api_key
  secret_version       = "2026-01"
}

variable "openai_api_key" {
  type      = string
  sensitive = true
}

# Make the binding the organisation's default credential for the provider.
resource "xema_credential_default" "openai" {
  scope_tier = "org"
  llm_provider = {
    slug     = "openai"
    base_url = "https://api.openai.com/v1"
  }
  credential_binding_id = xema_credential_binding.openai.id
}

# The installation's egress destination policy (installation owner only).
resource "xema_egress_destinations" "installation" {
  kind = "public-only"
}
