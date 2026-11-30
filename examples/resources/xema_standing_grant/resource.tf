# The provider needs `api_base_url` (or XEMA_API_BASE_URL) for this resource, and a person's
# own org-admin credential: the API refuses a service or delegation token.
resource "xema_standing_grant" "ci_install" {
  subject_kind = "service_principal"
  subject_ref  = xema_service_principal.ci.id
  capability   = "biome:install@1"
  environment  = "production"

  # Write-only (Terraform 1.11+): stored on the grant and in the audit entry, never in state.
  reason = "The release pipeline installs the acme-* biomes from the develop channel."

  # Optional scope over the attributes the capability's owner declares.
  where = jsonencode({ each = "target", in = ["space:org-root"] })
}

# Import by grant id; the plan is empty when the configuration matches the grant:
#   terraform import xema_standing_grant.ci_install <grant-id>
