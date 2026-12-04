# The provider needs `api_base_url` (or XEMA_API_BASE_URL) for this resource, and its token must
# be an Installation Owner's own user token (not a service principal's). No org header is sent.

# Two durable owners (no `until`): the installation always keeps at least one.
resource "xema_installation_binding" "owner_ada" {
  subject = "user:cmx3h7u0p000x0ivy8u8ykjsz"
}

resource "xema_installation_binding" "owner_grace" {
  role    = "installation_owner"
  subject = "user:cmx3h7u0p000y0ivy9v9zlktb"
}

# An administrator until the end of the year. Changing `until` replaces the binding.
resource "xema_installation_binding" "admin_linus" {
  role    = "installation_admin"
  subject = "user:cmx3h7u0p000z0ivyaw0amluc"
  until   = "2027-12-31T23:59:59Z"
}

# Import by `<role>/<subject>`; the plan is empty when the configuration matches:
#   terraform import xema_installation_binding.owner_ada installation_owner/user:cmx3h7u0p000x0ivy8u8ykjsz
