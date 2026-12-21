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

# Only the release managers may merge into main. Bitbucket needs the group to have write access first:
# taking its slug from the permission makes Terraform grant the permission before the restriction.
resource "bitbucket_repository_group_permission" "release_managers" {
  workspace  = "acme"
  repository = "website"
  group_slug = "4f3a1c2e-8b7d-4e6f-9a0b-1c2d3e4f5a6b"
  permission = "write"
}

resource "bitbucket_branch_restriction" "main_merges" {
  workspace  = "acme"
  repository = "website"
  kind       = "restrict_merges"
  pattern    = "main"
  groups     = [bitbucket_repository_group_permission.release_managers.group_slug]
}

# No force push to the branching model's production branch.
resource "bitbucket_branch_restriction" "production_force" {
  workspace         = "acme"
  repository        = "website"
  kind              = "force"
  branch_match_kind = "branching_model"
  branch_type       = "production"
}
