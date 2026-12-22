terraform {
  required_providers {
    bitbucket = {
      source = "alserda-nl/bitbucket"
    }
  }
}

# An API token: the Atlassian account's email address and the token. Left out, both are read from
# BITBUCKET_EMAIL and BITBUCKET_API_TOKEN.
provider "bitbucket" {
  email     = "someone@example.com"
  api_token = var.bitbucket_api_token

  # Optional: the workspace of every resource and data source that leaves its own out.
  workspace = "acme"

  # Optional: how many requests the provider sends Bitbucket in a second at most.
  requests_per_second = 8

  # Optional: how long the provider keeps trying while Bitbucket answers nothing but 429.
  rate_limit_timeout = "5m"

  # Optional: how the provider reads an object back after a write.
  verify = {
    interval     = "3s"
    max_attempts = 20
  }
}

# Ephemeral, so a saved plan file holds no token either.
variable "bitbucket_api_token" {
  type      = string
  sensitive = true
  ephemeral = true
}
