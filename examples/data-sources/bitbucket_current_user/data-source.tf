data "bitbucket_current_user" "me" {}

# The UUID of the account the provider logs in with. A branch restriction's users take it, unless the
# login is an OAuth consumer.
output "my_uuid" {
  value = data.bitbucket_current_user.me.uuid
}

output "primary_email" {
  value = one([for address in data.bitbucket_current_user.me.email : address.email if address.is_primary])
}
