# A laptop's key for the account whose API token the provider logs in with, until the end of January 2027.
data "bitbucket_current_user" "me" {}

resource "bitbucket_user_ssh_key" "laptop" {
  user       = data.bitbucket_current_user.me.uuid
  key        = file("${path.module}/laptop.pub")
  label      = "laptop"
  expires_on = "2027-01-31"
}
