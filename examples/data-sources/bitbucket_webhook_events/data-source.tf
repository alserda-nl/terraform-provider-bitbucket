data "bitbucket_webhook_events" "repository" {
  subject_type = "repository"
}

# A webhook for every pull request event a repository's webhooks can send.
resource "bitbucket_webhook" "pull_requests" {
  workspace  = "acme"
  repository = "website"
  url        = "https://ci.example.com/bitbucket/pull-requests"
  events = [
    for event in data.bitbucket_webhook_events.repository.events : event.event
    if event.category == "Pull Request"
  ]
}
