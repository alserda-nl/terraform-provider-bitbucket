# Two approvals before a pull request merges into main.
resource "bitbucket_branch_restriction" "approvals" {
  workspace  = "acme"
  repository = "website"
  kind       = "require_approvals_to_merge"
  pattern    = "main"
  value      = 2
}

# Only one account may push to the release branches.
resource "bitbucket_branch_restriction" "release_push" {
  workspace  = "acme"
  repository = "website"
  kind       = "push"
  pattern    = "release/*"
  users      = ["{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"]
}

# No force push to the branching model's production branch.
resource "bitbucket_branch_restriction" "production_force" {
  workspace         = "acme"
  repository        = "website"
  kind              = "force"
  branch_match_kind = "branching_model"
  branch_type       = "production"
}
