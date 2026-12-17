resource "bitbucket_deployment_environment" "review" {
  workspace        = "acme"
  repository       = "website"
  name             = "Review"
  environment_type = "Test"
}

# Only the repository's administrators may deploy to it.
resource "bitbucket_deployment_environment" "production" {
  workspace        = "acme"
  repository       = "website"
  name             = "Production"
  environment_type = "Production"
  restrictions = {
    admin_only = true
  }
}
