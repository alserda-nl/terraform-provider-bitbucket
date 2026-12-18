# Every hour, the custom pipeline "nightly" of the main branch.
resource "bitbucket_pipeline_schedule" "hourly" {
  workspace    = "acme"
  repository   = "website"
  enabled      = true
  cron_pattern = "0 0 * * * ? *"

  target = {
    ref_name = "main"
    ref_type = "branch"
    selector = {
      type    = "custom"
      pattern = "nightly"
    }
  }
}
