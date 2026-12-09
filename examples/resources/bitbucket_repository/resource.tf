resource "bitbucket_repository" "website" {
  workspace         = "acme"
  project_key       = "WEB"
  name              = "Website"
  description       = "The website."
  language          = "go"
  pipelines_enabled = true
}

# A public repository, in a public project, whose slug is not the one Bitbucket makes from its name.
resource "bitbucket_repository" "docs" {
  workspace   = "acme"
  project_key = "OSS"
  name        = "Documentation"
  slug        = "docs"
  is_private  = false
}
