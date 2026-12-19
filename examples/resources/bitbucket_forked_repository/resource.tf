# A fork of acme/website for the documentation team, in its own project.
resource "bitbucket_forked_repository" "docs" {
  workspace   = "acme"
  name        = "Website docs"
  project_key = "DOCS"
  description = "The website, for the documentation's changes"

  parent = {
    workspace  = "acme"
    repository = "website"
  }
}
