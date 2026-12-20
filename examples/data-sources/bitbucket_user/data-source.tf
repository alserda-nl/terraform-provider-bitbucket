data "bitbucket_user" "reviewer" {
  uuid = "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"
}

output "reviewer_name" {
  value = data.bitbucket_user.reviewer.display_name
}
