# One account, by its UUID, is the project's default reviewer.
resource "bitbucket_project_default_reviewers" "web" {
  workspace   = "acme"
  project_key = "WEB"
  reviewers   = ["{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"]
}
