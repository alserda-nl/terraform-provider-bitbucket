# A laptop's key for the account of jane.doe@example.com, until the end of January 2027.
data "bitbucket_workspace_members" "jane" {
  workspace = "acme"
  emails    = ["jane.doe@example.com"]
}

resource "bitbucket_user_ssh_key" "laptop" {
  user       = one(data.bitbucket_workspace_members.jane.members)
  key        = file("${path.module}/laptop.pub")
  label      = "laptop"
  expires_on = "2027-01-31"
}
