# xema_process_org_image (Resource)

The boot image one of the organization's processes runs, through biome-host-api. It needs the provider's `org` and
`api_base_url`.

## Who may manage it

The service decides. A machine login (service principal) needs a custom role of its organization that names these
operations exactly: `biome:platform.lifecycle.processes.read` and `biome:process.org-image.select` (select and remove).

Select and remove admit a machine login. The process read does not yet, so a plan or apply of this resource takes a
person until the service admits it.

## Example

```terraform
# The provider needs `org` and `api_base_url`.

resource "xema_process_org_image" "worker" {
  process     = "worker"
  revision_id = xema_org_runtime_boot_image.tools.revision_id
  image_class = xema_org_runtime_boot_image.tools.boot_image_class
}
```

## Schema

### Required

- `process` (String) The process's name. A change replaces the resource.
- `revision_id` (String) The boot image revision it runs.
- `image_class` (String) `common`, `privileged`, `web-access` or `chromium-jre`.

### Read-Only

- `org_id` (String) The organization it belongs to.

## Lifecycle

A process that already runs another selected image is never taken over by a create: import it. Destroy returns the
process to the deployment's image. A process managed here must not also follow an automatic base update policy, which
would move the image and show as drift.

## Another organization

Only a retired, withdrawn or removed selection leaves the state. What the service does not list at all is an error,
and so is a provider speaking for another organization than `org_id`.

## Import

```shell
terraform import xema_process_org_image.worker <process>
```

The service does not state `image_class` back: a change made elsewhere to it does not show, and after an import the first
apply selects the declared one.
