data "bitbucket_groups" "acme" {
  workspace = "acme"
}

# The names of each group's members, by the group's slug.
output "members_by_group" {
  value = {
    for group in data.bitbucket_groups.acme.groups :
    group.slug => [for member in group.members : member.display_name]
  }
}
