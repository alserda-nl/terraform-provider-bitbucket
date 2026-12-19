# The developers group holds the write permission on the repository.
resource "bitbucket_repository_group_permission" "developers" {
  workspace  = "acme"
  repository = "website"
  group_slug = "developers"
  permission = "write"
}

# In a workspace administered at admin.atlassian.com, a group's slug is its UUID without braces.
resource "bitbucket_repository_group_permission" "reviewers" {
  workspace  = "acme"
  repository = "website"
  group_slug = "0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f"
  permission = "read"
}
