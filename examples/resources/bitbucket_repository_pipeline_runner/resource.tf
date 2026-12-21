# Create the runner in Bitbucket, which shows its OAuth client secret once, and import it.
import {
  to = bitbucket_repository_pipeline_runner.build
  id = "acme/website/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"
}

resource "bitbucket_repository_pipeline_runner" "build" {
  workspace  = "acme"
  repository = "website"
  name       = "build-1"
  labels     = ["self.hosted", "linux", "build"]
}
