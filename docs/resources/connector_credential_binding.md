# xema_connector_credential_binding (Resource)

An organisation-tier credential binding for a connector: the sealed credential a `xema_connection` uses to reach the
connector's service. The connector's declared credential schema decides the accepted `credential_kind` and field keys;
the provider hard-codes none, and the server's 422 names the declared ones. The configuration and state never carry the
secret. Model-provider keys use `xema_credential_binding` instead.

## Example

```terraform
variable "erp_password" {
  type      = string
  sensitive = true
}

resource "xema_connector_credential_binding" "erp" {
  connector       = "example-erp"
  credential_kind = "basic"

  credential_fields = {
    username = "svc-xema"
  }

  secret_fields  = { password = var.erp_password } # sensitive, write-only (Terraform 1.11+)
  secret_version = "2026-11"                            # change together with secret_fields to rotate
}

resource "xema_connection" "erp" {
  provider_slug         = "example-erp"
  name                  = "erp"
  scope_tier            = "org"
  credential_kind       = "basic"
  endpoint              = "https://flow.example.test"
  credential_binding_id = xema_connector_credential_binding.erp.id
}

# Import by the credential broker's binding id:
#   terraform import xema_connector_credential_binding.erp <binding-id>
```

## Schema

### Required

- `connector` (String) The connector slug, for example `example-erp`. A change replaces the binding.
- `credential_kind` (String) The credential kind the connector declares, for example `basic`. A change replaces the binding.

### Optional

- `scope_tier` (String) The scope tier; `org` (the default). A change replaces the binding.
- `credential_fields` (Map of String) The non-secret fields of the credential kind, for example `username`. Updates in place.
- `secret_fields` (Map of String, Sensitive, Write-only) The secret fields of the credential kind, for example `password`. Read from the configuration only, never stored in the plan or state, and never returned by the service. Needs Terraform 1.11 or later.
- `secret_version` (String) A label you choose for the secret; required with `secret_fields`. Change it, together with `secret_fields`, to rotate the secret in place.
- `allowed_capabilities` (List of String) Capabilities the binding may be used for. Updates in place.
- `allowed_actions` (List of String) Actions the binding may be used for. Updates in place.
- `allowed_resources` (List of String) Resources the binding may be used on. Updates in place.

### Read-Only

- `id` (String) The credential broker's binding id.
- `version` (Number) The binding's version, advanced by each in-place change or rotation.

## Import

Import by the broker's binding id:

```shell
terraform import xema_connector_credential_binding.erp <binding-id>
```

## Notes

- Name it from `xema_connection` with `credential_binding_id = xema_connector_credential_binding.<name>.id`, and
  set the connection's `credential_kind` to the binding's `credential_kind`.
- `secret_fields` is sent on create and only when `secret_version` changes. Changing `secret_fields` alone never
  rotates the secret, and an ordinary re-apply never rotates. A rotation keeps the binding id, so the connection keeps
  its `credential_binding_id`. Changing `secret_version` without `secret_fields` is refused, so a rotation is never
  recorded without a secret.
- An imported binding has no `secret_version` in state, so the first apply that sets one rotates the secret.
- The provider validates no kind or key: an unknown connector, an undeclared kind or a wrong key is refused by the
  server (422), and the error shows its code and message.
- `credential_fields` and the allow-lists update in place; scope tier, connector and credential kind replace.
- Destroy revokes the binding; a binding already revoked or gone (404) is a successful destroy, and a binding revoked
  outside Terraform leaves state on the next refresh.
- The server accepts this form from the control-plane release that adds connection-kind bindings (XEMA-12140); until
  then a create answers 422.
