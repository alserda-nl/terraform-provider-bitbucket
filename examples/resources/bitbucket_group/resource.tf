# The developers group, with email forwarding to its members turned off.
resource "bitbucket_group" "developers" {
  workspace                 = "acme"
  name                      = "developers"
  email_forwarding_disabled = true
}
