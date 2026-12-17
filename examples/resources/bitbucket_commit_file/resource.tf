resource "bitbucket_commit_file" "readme" {
  workspace      = "acme"
  repository     = "website"
  branch         = "main"
  path           = "README.md"
  content        = "# Website\n"
  commit_message = "Add the README"
  commit_author  = "Terraform <terraform@example.org>"
}
