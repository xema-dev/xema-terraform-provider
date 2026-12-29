# xema_org_runtime_image (Resource)

A worker image of the organization, through workspace-orchestrator-api: the declared repository and digest are its stable
release. It needs the provider's `org` and `api_base_url`.

## Who may manage it

The service decides. A machine login (service principal) needs a custom role of its organization that names these
operations exactly: `workspace:org-runtime-image.list`, `.revisions.list`, `.history.list`, `.create`, `.retire.create`.

No route of a worker image admits a machine login yet: managing this resource takes a person until the service admits it.

## Example

```terraform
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
```

## Schema

### Required

- `slug` (String) The image's name in the organization. A change replaces the image.
- `repository` (String) The bare repository, without tag or digest.
- `digest` (String) The image digest, `sha256:...`.
- `acknowledged_relinquished_controls` (Set of String) The platform controls a contained image gives up; exactly the set `GET /org-runtime-images/relinquished-controls` names.

### Optional

- `registry_credential_binding_id` (String) The credential binding the registry is pulled with.

### Read-Only

- `org_id` (String) The organization it belongs to.
- `id` (String) The image's resource id.
- `revision_id` (String) The revision that is the stable release.

## Lifecycle

A change of the content registers a new revision and releases it, including a content that was released before. A
rollback made elsewhere shows in the next plan. An image that already has a release is never adopted by a create: import
it. Destroy retires the image; declaring the slug again registers it again.

## Another organization

Only a retired, withdrawn or removed selection leaves the state. What the service does not list at all is an error,
and so is a provider speaking for another organization than `org_id`.

Destroying a worker image that is in use is not refused; later launches that need it are.

If an apply fails because the release did not settle, or its answer was lost, and the release takes effect later, the
next apply asks you to import the image.

## Import

```shell
terraform import xema_org_runtime_image.tools <resource id>
```
