# The pipelines' SSH connections to the build server, with the ed25519 key that
# `ssh-keyscan -t ed25519 build.example.com` prints as its third word.
resource "bitbucket_pipeline_ssh_known_host" "build" {
  workspace  = "acme"
  repository = "website"
  hostname   = "build.example.com"

  public_key = {
    key_type = "ssh-ed25519"
    key      = "AAAAC3NzaC1lZDI1NTE5AAAAIN5WL1cpc8trWLQIAPrnZ3rYzAVu2sHH12A/ilpx6aVv"
  }
}
