# Creating an org is an installation operation: use a provider with a platform-admin token and no org.
resource "xema_org" "acme" {
  provider     = xema.operator
  name         = "acme"
  display_name = "Acme"

  # The org's first owner, applied only at creation. An existing verified account becomes the owner;
  # a new address gets an owner invitation and a set-password mail.
  owner = {
    email = "first.owner@acme.example"
  }
}

# Import by the org id (owner is not read back; an imported org has it null):
#   terraform import xema_org.acme <org id>
