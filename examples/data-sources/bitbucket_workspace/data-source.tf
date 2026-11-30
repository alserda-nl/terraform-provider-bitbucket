data "bitbucket_workspace" "acme" {
  workspace = "acme"
}

output "acme_uuid" {
  value = data.bitbucket_workspace.acme.id
}
