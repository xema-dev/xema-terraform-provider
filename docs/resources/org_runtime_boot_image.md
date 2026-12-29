# xema_org_runtime_boot_image (Resource)

A finished build of a workspace image variant, registered as an image a process boots, through
workspace-orchestrator-api. It needs the provider's `org` and `api_base_url`. Building the variant stays a build step.
The `xema_workspace_image_variant` data source gives a variant's `built_at` by `slug`.

## Who may manage it

The service decides. A machine login (service principal) needs a custom role of its organization that names these
operations exactly: `workspace:org-runtime-image.list`, `.revisions.list`, `.boot-register` (register and withdraw) and
`container-image:workspace-image-variant.list`.

Register and withdraw admit a machine login. The image list, the revision reads and the variants read do not yet, so a
plan or apply of this resource takes a person until the service admits it.

## Example

```terraform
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
```

## Schema

### Required

- `variant_slug` (String) The variant whose build is registered. A change replaces the resource.
- `built_at` (String) When the build meant was made (RFC 3339). Another instant replaces the resource.

### Read-Only

- `org_id` (String) The organization it belongs to.
- `id` (String) `<resource id>/<revision id>`.
- `resource_id` (String) The image the revision belongs to.
- `revision_id` (String) The registered revision.
- `digest` (String) The digest of the build.
- `boot_image_class` (String) The boot image class of the build.

## Lifecycle

Destroy withdraws the revision; a process running it keeps running. Use `create_before_destroy`. When a variant is built
again and gives the same image, the service gives the newer build the same revision: the provider then does not
withdraw it, and says so. A revision withdrawn elsewhere leaves the state, and the next apply is refused by the service
until the variant is built again.

## Another organization

Only a retired, withdrawn or removed selection leaves the state. What the service does not list at all is an error,
and so is a provider speaking for another organization than `org_id`.

A process running a withdrawn revision keeps running but cannot start again.

## Import

```shell
terraform import xema_org_runtime_boot_image.tools <resource id>/<revision id>
```

The service does not state `built_at`. After an import the first apply records the declared value only when the
variant's build at that time has the imported digest; otherwise it fails, records nothing and names the variant's current
`built_at`. Set that value: when the current build is the imported image, the next apply records it. To move to another
build, also set `create_before_destroy = true` in the resource's `lifecycle` before `terraform apply -replace=<address>`.
Destroy before create withdraws the imported revision, and the create may then be refused.
