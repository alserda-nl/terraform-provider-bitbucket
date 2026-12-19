data "bitbucket_pipeline_oidc_config" "acme" {
  workspace = "acme"
}

# The issuer a cloud provider's trust setup takes for the tokens of acme's pipeline steps.
output "issuer" {
  value = data.bitbucket_pipeline_oidc_config.acme.issuer
}

output "signing_algorithms" {
  value = jsondecode(data.bitbucket_pipeline_oidc_config.acme.oidc_config).id_token_signing_alg_values_supported
}
