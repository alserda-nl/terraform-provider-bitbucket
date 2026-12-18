# The deploy server's key.
resource "bitbucket_deploy_key" "deploy" {
  workspace  = "acme"
  repository = "website"
  key        = file("${path.module}/deploy.pub")
  label      = "deploy server"
}
