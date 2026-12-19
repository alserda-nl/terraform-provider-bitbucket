# Jane, found by her address, holds the create-repo permission on the project.
data "bitbucket_workspace_members" "jane" {
  workspace = "acme"
  emails    = ["jane.doe@example.com"]
}

resource "bitbucket_project_user_permission" "jane" {
  workspace   = "acme"
  project_key = "WEB"
  user_id     = one(data.bitbucket_workspace_members.jane.members)
  permission  = "create-repo"
}
