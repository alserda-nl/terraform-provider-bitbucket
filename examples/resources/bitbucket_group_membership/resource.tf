# An account in the developers group, by its UUID as Bitbucket answers it.
resource "bitbucket_group_membership" "jane" {
  workspace  = "acme"
  group_slug = bitbucket_group.developers.slug
  uuid       = "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"
}
