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
