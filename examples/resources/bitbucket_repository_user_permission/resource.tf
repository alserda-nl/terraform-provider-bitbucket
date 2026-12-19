# Jane, found by her address, holds the write permission on the repository.
data "bitbucket_workspace_members" "jane" {
  workspace = "acme"
  emails    = ["jane.doe@example.com"]
}

resource "bitbucket_repository_user_permission" "jane" {
  workspace  = "acme"
  repository = "website"
  user_id    = one(data.bitbucket_workspace_members.jane.members)
  permission = "write"
}
