data "bitbucket_workspace_members" "acme" {
  workspace = "acme"
}

# The members' UUIDs, which a branch restriction's users take.
output "member_uuids" {
  value = data.bitbucket_workspace_members.acme.members
}
