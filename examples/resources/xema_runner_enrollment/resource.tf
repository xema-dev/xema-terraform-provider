# The provider needs `api_base_url`. With `org` the runner is the organization's.

resource "xema_runner_enrollment" "build_1" {
  execution_target_id     = xema_execution_target.build.id
  name                    = "build-1"
  allowed_environment_ids = ["development"]
  max_trust_tier          = "trusted"
  allowed_localities      = ["customer-private"]
  allowed_kinds           = ["local"]
}
