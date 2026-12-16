resource "bitbucket_repository_variable" "deploy_host" {
  workspace  = "acme"
  repository = "website"
  key        = "DEPLOY_HOST"
  value      = "web-01.example.com"
}

# A secret from Vault that stays out of the plan and the state, through a write-only argument.
ephemeral "vault_kv_secret_v2" "deploy" {
  mount = "secret"
  name  = "ci/website"
}

resource "bitbucket_repository_variable" "deploy_token" {
  workspace        = "acme"
  repository       = "website"
  key              = "DEPLOY_TOKEN"
  value_wo         = ephemeral.vault_kv_secret_v2.deploy.data["token"]
  value_wo_version = 1 # raise it to send a new token
  secured          = true
}
