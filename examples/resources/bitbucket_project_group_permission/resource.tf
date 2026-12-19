# The developers group holds the write permission on the project.
resource "bitbucket_project_group_permission" "developers" {
  workspace   = "acme"
  project_key = "WEB"
  group_slug  = "developers"
  permission  = "write"
}
