# The provider needs `org` and `api_base_url`.

resource "xema_org_runtime_image" "tools" {
  slug       = "tools"
  repository = "registry.example.com/team/tools"
  digest     = "sha256:4f5d1f0c2b1c9a0f6a3b1d7e8c9f0a1b2c3d4e5f60718293a4b5c6d7e8f90a1b"

  # Exactly the controls a contained image gives up.
  acknowledged_relinquished_controls = [
    "tool-admission-and-asks",
    "built-in-tool-rules",
    "tool-executed-facts",
    "tool-surface-assertion",
    "in-runtime-webfetch-denial",
  ]
}
