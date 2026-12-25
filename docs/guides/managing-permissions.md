---
page_title: "Managing permissions"
description: |-
  How one configuration manages permissions on repositories and projects next to everything else, as Bitbucket takes a change of a permission only from an API token.
---

# Managing permissions

Four resources grant permissions: `bitbucket_repository_group_permission` and `bitbucket_repository_user_permission` on a repository, `bitbucket_project_group_permission` and `bitbucket_project_user_permission` on a project. Bitbucket takes a change of a permission only from an API token. With an OAuth consumer the plan succeeds and the apply fails with Bitbucket's answer:

```text
This API is only accessible with the following authentication types: apppassword, session, api_token
```

[Bitbucket's API documentation](https://developer.atlassian.com/cloud/bitbucket/rest/) refuses an OAuth consumer for nothing else this provider manages, so a configuration can keep its consumer for the rest and add an API token for these four. A configuration that logs in with an API token for everything needs no second login, only the scopes under [The API token](#the-api-token).

## Two logins in one configuration

Write two provider blocks, the second with an `alias`. A permission resource chooses the second with `provider`; a resource that chooses none takes the first:

```terraform
provider "bitbucket" {
  workspace       = "acme"
  oauth_client_id = "the-consumers-key"
}

provider "bitbucket" {
  alias     = "permissions"
  workspace = "acme"
  email     = "terraform@example.com"
}

resource "bitbucket_repository" "website" {
  project_key = "WEB"
  name        = "website"
}

resource "bitbucket_group" "developers" {
  name = "developers"
}

resource "bitbucket_repository_group_permission" "website_developers" {
  provider = bitbucket.permissions

  repository = bitbucket_repository.website.slug
  group_slug = bitbucket_group.developers.slug
  permission = "write"
}
```

Each block names its kind of login, so both secrets can come from the environment: the first block reads `BITBUCKET_OAUTH_CLIENT_SECRET` and the second `BITBUCKET_API_TOKEN`.

## In a module

A module that grants permissions names the second login in its `required_providers`, and its permission resources choose it as above:

```terraform
terraform {
  required_providers {
    bitbucket = {
      source                = "alserda-nl/bitbucket"
      configuration_aliases = [bitbucket.permissions]
    }
  }
}
```

Each call passes both, as a module whose call has `providers` inherits no other provider block:

```terraform
module "website" {
  source = "./modules/repository"

  providers = {
    bitbucket             = bitbucket
    bitbucket.permissions = bitbucket.permissions
  }
}
```

## The API token

- **Its account needs the admin permission** on each repository or project whose permissions it changes.
- **For repositories it needs the scopes** `read:repository:bitbucket`, `admin:repository:bitbucket`, `write:permission:bitbucket` and `delete:permission:bitbucket`. For projects it needs `read:project:bitbucket` and `admin:project:bitbucket` instead of the first two.
- **It lasts [a year at most](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/).** Every plan reads the permissions with it, so once it has expired every plan fails, also one that changes something else. Until there is a new token, `terraform apply -refresh=false` still changes the resources of the other login.

With the token's end date in the configuration, a `check` block warns in every plan of the last 30 days, and fails none:

```terraform
locals {
  permissions_token_expires = "2027-06-01T00:00:00Z"
}

check "permissions_token" {
  assert {
    condition     = timecmp(plantimestamp(), timeadd(local.permissions_token_expires, "-720h")) < 0
    error_message = "The API token that manages the permissions expires on ${local.permissions_token_expires}. Replace it."
  }
}
```

## Permissions that exist already

A create refuses a group or a user that holds a permission there already, and names its import id. An `import` block takes the login of the resource it imports to:

```terraform
import {
  to = bitbucket_repository_group_permission.website_developers
  id = "acme/website/developers"
}
```

## Before the first apply

- **It may send e-mails.** According to [an open Atlassian issue](https://jira.atlassian.com/browse/BCLOUD-24211), Bitbucket e-mails everyone with access to a repository each time a group's permission on it is granted or changed through the API. Start with one repository to see what arrives, or grant the permission on the project, which Atlassian names as the way around it.
- **A branch restriction comes after the permission.** Bitbucket refuses a group in `bitbucket_branch_restriction` that may not write to the repository. Take the group's slug from its permission resource, and Terraform grants the permission first, also when the two resources have different logins.
