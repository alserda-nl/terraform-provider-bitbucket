resource "bitbucket_webhook" "deploys" {
  workspace   = "acme"
  repository  = "website"
  description = "Deploys"
  url         = "https://ci.example.com/bitbucket"
  events      = ["repo:push", "pullrequest:fulfilled"]
}

# A secret from Vault that stays out of the plan and the state, through a write-only argument.
ephemeral "vault_kv_secret_v2" "hooks" {
  mount = "secret"
  name  = "ci/website"
}

resource "bitbucket_webhook" "signed" {
  workspace         = "acme"
  repository        = "website"
  description       = "Signed deploys"
  url               = "https://ci.example.com/bitbucket/signed"
  events            = ["repo:push"]
  secret_wo         = ephemeral.vault_kv_secret_v2.hooks.data["hook_secret"]
  secret_wo_version = 1 # raise it to send a new secret
}
