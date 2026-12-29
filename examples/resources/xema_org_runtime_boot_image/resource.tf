# The provider needs `org` and `api_base_url`. The variant is built outside Terraform.

data "xema_workspace_image_variant" "tools" {
  slug = "tools"
}

resource "xema_org_runtime_boot_image" "tools" {
  variant_slug = data.xema_workspace_image_variant.tools.slug
  built_at     = data.xema_workspace_image_variant.tools.built_at

  # A process moves to the new revision before the old one is withdrawn.
  lifecycle {
    create_before_destroy = true
  }
}
