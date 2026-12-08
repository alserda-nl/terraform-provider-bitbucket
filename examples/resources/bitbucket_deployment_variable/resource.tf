resource "bitbucket_deployment_variable" "api_url" {
  workspace   = "acme"
  repository  = "website"
  environment = "{4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d}" # the environment's UUID, in braces
  key         = "API_URL"
  value       = "https://api.example.com"
}

# A secret that stays out of the plan and the state, through a write-only argument.
variable "api_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "bitbucket_deployment_variable" "api_token" {
  workspace        = "acme"
  repository       = "website"
  environment      = "{4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d}"
  key              = "API_TOKEN"
  value_wo         = var.api_token
  value_wo_version = 1 # raise it to send a new token
  secured          = true
}
