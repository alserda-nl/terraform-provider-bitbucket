resource "bitbucket_commit_file" "readme" {
  workspace  = "acme"
  repository = "website"
  branch     = "main"
  path       = "README.md"
  content    = "# Website\n"
}

resource "bitbucket_branch" "develop" {
  workspace  = "acme"
  repository = "website"
  name       = "develop"

  depends_on = [bitbucket_commit_file.readme]
}

# Development on develop, made in the same apply; production on the main branch; release
# branches off. The feature, bugfix and hotfix types keep Bitbucket's defaults.
resource "bitbucket_repository_branching_model" "website" {
  workspace  = "acme"
  repository = "website"

  development = {
    name = bitbucket_branch.develop.name
  }
  production = {
    enabled = true
  }
  branch_type = [
    { kind = "release", enabled = false },
  ]
}
