variable "novacura_password" {
  type      = string
  sensitive = true
}

# A basic credential for a connector. The connector's declared credential schema decides
# the accepted kinds and field keys; the server refuses an undeclared one with a 422.
resource "xema_connector_credential_binding" "novacura" {
  connector       = "novacura-flow"
  credential_kind = "basic"

  credential_fields = {
    username = "svc-aura"
  }

  secret_fields  = { password = var.novacura_password } # sensitive, write-only (Terraform 1.11+)
  secret_version = "2026-11"                            # change together with secret_fields to rotate
}

resource "xema_connection" "novacura" {
  provider_slug         = "novacura-flow"
  name                  = "novacura"
  scope_tier            = "org"
  credential_kind       = "basic"
  endpoint              = "https://flow.example.test"
  credential_binding_id = xema_connector_credential_binding.novacura.id
}

# Import by the credential broker's binding id:
#   terraform import xema_connector_credential_binding.novacura <binding-id>
