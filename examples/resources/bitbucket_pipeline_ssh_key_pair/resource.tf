resource "bitbucket_pipeline_ssh_key_pair" "deploys" {
  workspace   = "acme"
  repository  = "deploys"
  private_key = file("${path.module}/pipelines_ed25519")
}

# A key Terraform never stores: Bitbucket keeps the private half, and public_key holds the public one.
ephemeral "tls_private_key" "website" {
  algorithm = "ED25519"
}

resource "bitbucket_pipeline_ssh_key_pair" "website" {
  workspace              = "acme"
  repository             = "website"
  private_key_wo         = ephemeral.tls_private_key.website.private_key_openssh
  private_key_wo_version = 1 # raise it to make and send a new pair
}

# The public key for the hosts the pipelines reach.
output "website_pipelines_public_key" {
  value = bitbucket_pipeline_ssh_key_pair.website.public_key
}
