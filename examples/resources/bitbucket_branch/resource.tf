# A new repository has no branch until its first commit.
resource "bitbucket_commit_file" "readme" {
  workspace  = "acme"
  repository = "website"
  branch     = "main"
  path       = "README.md"
  content    = "# Website\n"
}

# Made at the main branch, after the commit that gives the repository its main branch.
resource "bitbucket_branch" "develop" {
  workspace  = "acme"
  repository = "website"
  name       = "develop"

  depends_on = [bitbucket_commit_file.readme]
}

# Made at another branch.
resource "bitbucket_branch" "release" {
  workspace  = "acme"
  repository = "website"
  name       = "release/1.0"
  target     = bitbucket_branch.develop.name
}
