# Development on develop, production on the main branch and feature branches under feat/. The bugfix,
# hotfix and release types keep Bitbucket's defaults.
resource "bitbucket_project_branching_model" "web" {
  workspace   = "acme"
  project_key = "WEB"

  development = {
    name = "develop"
  }
  production = {
    enabled = true
  }
  branch_type = [
    { kind = "feature", prefix = "feat/" },
  ]
}
