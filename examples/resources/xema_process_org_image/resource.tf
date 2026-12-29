# The provider needs `org` and `api_base_url`.

resource "xema_process_org_image" "worker" {
  process     = "worker"
  revision_id = xema_org_runtime_boot_image.tools.revision_id
  image_class = xema_org_runtime_boot_image.tools.boot_image_class
}
