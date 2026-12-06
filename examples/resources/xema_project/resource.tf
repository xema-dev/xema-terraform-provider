# A service-managed project, found by its key (data "xema_project" { managed_key = ... }).
resource "xema_project" "gim" {
  name        = "GIM"
  description = "Grid incidents demo"
  managed_key = "forge:gim"
}

# Import by the project id (an imported project is adopted: destroy leaves it in place):
#   terraform import xema_project.gim <project id>
