# A role bound to a team in one environment, until a fixed time.
resource "xema_authorization_binding" "reviewers" {
  definition_id = xema_role.reviewer.id

  principal = {
    kind = "team"
    ref  = xema_team.reviewers.id
  }

  environment_ref = "env-staging"
  until           = "2030-01-01T00:00:00Z"
}

# An installed biome's role bound by its name (`<domain>:<role>`), with no role
# definition id. The plan fails, naming the biome and the role, when no biome
# installed in the organization offers it.
resource "xema_authorization_binding" "finance_managers" {
  target_kind = "named"
  role_name   = "field-reporting:finance-manager"

  principal = {
    kind = "team"
    ref  = "team-id"
  }
}

# A capability bound to a membership, conditioned and narrowed.
resource "xema_authorization_binding" "billing_reader" {
  target_kind = "capability"
  capability  = "billing.read"

  principal = {
    kind = "membership"
    ref  = "membership-id"
  }

  where  = jsonencode({ attr = "env", neq = "prod" })
  except = ["billing.refund"]
}

# Import a binding that already stands (the id is in the 409 error):
#   terraform import xema_authorization_binding.reviewers <binding-id>
#
# Move an existing xema_role_assignment without destroying it (Terraform 1.8 or later):
#   moved {
#     from = xema_role_assignment.reviewers
#     to   = xema_authorization_binding.reviewers
#   }
