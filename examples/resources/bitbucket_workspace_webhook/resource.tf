resource "bitbucket_workspace_webhook" "repositories" {
  workspace   = "acme"
  description = "Repository events"
  url         = "https://ci.example.com/bitbucket/repositories"
  events      = ["repo:created", "repo:deleted", "repo:push"]
}

# A secret from Vault that stays out of the plan and the state, through a write-only argument.
ephemeral "vault_kv_secret_v2" "hooks" {
  mount = "secret"
  name  = "ci/workspace"
}

resource "bitbucket_workspace_webhook" "signed" {
  workspace         = "acme"
  description       = "Signed project events"
  url               = "https://ci.example.com/bitbucket/projects"
  events            = ["project:updated"]
  secret_wo         = ephemeral.vault_kv_secret_v2.hooks.data["hook_secret"]
  secret_wo_version = 1 # raise it to send a new secret
}
