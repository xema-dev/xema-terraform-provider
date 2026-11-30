# A boundary: guests never exceed these actions, whatever roles they hold.
# `effect = "cap"` is the boundary; there is no separate boundary resource.
resource "xema_guardrail" "guest_ceiling" {
  effect = "cap"

  applies = {
    actions      = ["project.read", "document.read"]
    subject_kind = "guest"
  }
}

# A guardrail at a project, until a fixed time, with parameters for its effect.
resource "xema_guardrail" "freeze" {
  scope_ref = "xema://orgs/org-1/projects/project-1"
  effect    = "ask"

  applies = {
    actions         = ["deployment.apply"]
    environment_ref = "env-prod"
    principals = [
      { kind = "team", ref = xema_team.release.id },
    ]
  }

  parameters = jsonencode({ reason = "release freeze" })
  until      = "2030-01-01T00:00:00Z"
}

# Import by the guardrail id:
#   terraform import xema_guardrail.guest_ceiling <guardrail-id>
