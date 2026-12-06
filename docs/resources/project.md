# xema_project (Resource)

A Xema project, managed through project-registry via the control plane.
With `managed_key` the project is service-managed: project-registry accepts a key only from a workload, so
control-plane-api creates the project presenting the caller's own context, and no person is seeded as its member.
The provider's org-admin token authorizes it; a person sending a key to project-registry directly is refused
(403 `PROJECT_MANAGED_KEY_WORKLOAD_REQUIRED`).

## Example

```terraform
# A service-managed project, found by its key (data "xema_project" { managed_key = ... }).
resource "xema_project" "gim" {
  name        = "GIM"
  description = "Grid incidents demo"
  managed_key = "forge:gim"
}

# Import by the project id (an imported project is adopted: destroy leaves it in place):
#   terraform import xema_project.gim <project id>
```

## Schema

### Required

- `name` (String) Project name (unique within the org).

### Optional

- `description` (String) Human-readable project description.
- `managed_key` (String) The project's natural key, `<namespace>:<id>` (for example `forge:gim`), unique per org. The create is get-or-create on the key: a project that already holds it is adopted with a warning, its name and description are set to the configuration, and destroy leaves it in place. The key is fixed at create, so setting or changing it replaces the project. The `installation` namespace is reserved and refused. Null for a project created without one.

### Read-Only

- `adopted` (Boolean) True when the project already existed and this resource took it over (a keyed create that found the key held, or an import). Destroy then only removes it from state and leaves the project in place, with a warning; a project this resource created is deleted.
- `id` (String) Service-minted project id (the control-plane physical id).
