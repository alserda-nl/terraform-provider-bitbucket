resource "bitbucket_project" "website" {
  workspace   = "acme"
  key         = "WEB"
  name        = "Website"
  description = "The website and the services behind it."
}

# A project anyone may see, with a picture.
resource "bitbucket_project" "open_source" {
  workspace  = "acme"
  key        = "OSS"
  name       = "Open source"
  is_private = false
  avatar     = "data:image/png;base64,${filebase64("${path.module}/oss.png")}"
}
