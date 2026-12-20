data "bitbucket_pipeline_oidc_config_keys" "acme" {
  workspace = "acme"
}

# The IDs of the keys that sign the tokens of acme's pipeline steps.
output "key_ids" {
  value = [for key in jsondecode(data.bitbucket_pipeline_oidc_config_keys.acme.keys).keys : key.kid]
}
