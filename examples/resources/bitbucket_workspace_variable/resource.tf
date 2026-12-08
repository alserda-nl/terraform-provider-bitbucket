resource "bitbucket_workspace_variable" "registry_user" {
  workspace = "acme"
  key       = "REGISTRY_USER"
  value     = "robot-ci"
}

# A secret from Vault that stays out of the plan and the state, through a write-only argument.
ephemeral "vault_kv_secret_v2" "registry" {
  mount = "secret"
  name  = "ci/registry"
}

resource "bitbucket_workspace_variable" "registry_password" {
  workspace        = "acme"
  key              = "REGISTRY_PASSWORD"
  value_wo         = ephemeral.vault_kv_secret_v2.registry.data["password"]
  value_wo_version = 1 # raise it to send a new password
  secured          = true
}
