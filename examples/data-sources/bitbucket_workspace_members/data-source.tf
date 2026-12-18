data "bitbucket_workspace_members" "acme" {
  workspace = "acme"
}

# The members' UUIDs, which a branch restriction's users take.
output "member_uuids" {
  value = data.bitbucket_workspace_members.acme.members
}

# Only the members with these addresses, each with its email: the address as the account has it,
# in whatever case, so the map's keys are lowercased for lookups.
data "bitbucket_workspace_members" "maintainers" {
  workspace = "acme"
  emails    = ["jane.doe@example.com", "john.doe@example.com"]
}

output "uuids_by_email" {
  value = { for member in data.bitbucket_workspace_members.maintainers.workspace_members : lower(member.email) => member.uuid }
}
