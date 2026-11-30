# The provider needs `api_base_url` (or XEMA_API_BASE_URL). The API admits the lend only for a
# person's own user token holding biome:service-consent.lend@1 (org admins by default); a service
# or delegation token is refused and the API's error is shown.
resource "xema_service_consent" "ci" {
  principal = xema_service_principal.ci.id
}
