# The two maintainers, found by their addresses, are the repository's default reviewers.
data "bitbucket_workspace_members" "maintainers" {
  workspace = "acme"
  emails    = ["jane.doe@example.com", "john.doe@example.com"]
}

resource "bitbucket_repository_default_reviewers" "website" {
  workspace  = "acme"
  repository = "website"
  reviewers  = data.bitbucket_workspace_members.maintainers.members
}
