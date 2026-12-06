# The organization's guests may use an application.
resource "xema_authorization_relationship" "guests_use_app" {
  object = {
    type = "app-platform_application"
    id   = "${var.org_id}|my-app"
  }
  relation = "granted_user"
  subject = {
    kind = "org-guests"
  }
}

# A team may use it too, until a date.
resource "xema_authorization_relationship" "reviewers_use_app" {
  object = {
    type = "app-platform_application"
    id   = "${var.org_id}|my-app"
  }
  relation = "granted_user"
  subject = {
    kind = "team"
    ref  = xema_team.reviewers.id
  }
  expires_at = "2030-01-01T00:00:00Z"
}
