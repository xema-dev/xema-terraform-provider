# A federated principal holds no client secret: it acts only through the
# federated credentials bound to it.
resource "xema_service_principal" "deploy" {
  name           = "deploy"
  display_name   = "Deploy pipeline"
  authentication = "federated"
}

# GitHub Actions: the exact subject of one workflow environment.
resource "xema_federated_credential" "github_prod" {
  service_principal_id = xema_service_principal.deploy.id
  issuer               = "https://token.actions.githubusercontent.com"
  subject              = "repo:acme/billing:environment:prod"
  # The audience the realm declares for this issuer, or that audience followed by / and more.
  # The workflow requests its OIDC token for this same audience.
  audience = "${var.github_audience}/${xema_service_principal.deploy.name}"
  claims = {
    repository_id       = "123456789"
    repository_owner_id = "987654321"
  }
  description = "billing prod deploy"
}

# Entra managed identity: the subject is the identity's object id.
resource "xema_federated_credential" "entra_mi" {
  service_principal_id = xema_service_principal.deploy.id
  issuer               = "https://login.microsoftonline.com/${var.tenant_id}/v2.0"
  subject              = var.managed_identity_object_id
  # No suffix: an Entra v2 managed-identity token carries the declared app id as aud.
  audience = var.entra_audience
  claims = {
    oid = var.managed_identity_object_id
  }
}
