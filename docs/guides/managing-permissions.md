---
page_title: "Managing permissions"
description: |-
  How one configuration manages permissions on repositories and projects next to everything else, as Bitbucket takes no change of a permission from an OAuth consumer.
---

# Managing permissions

Four resources grant permissions: `bitbucket_repository_group_permission` and `bitbucket_repository_user_permission` on a repository, `bitbucket_project_group_permission` and `bitbucket_project_user_permission` on a project. Bitbucket takes a change of a permission from an API token but not from an OAuth consumer, so the provider refuses one in the plan when its provider block logs in with a consumer:

```text
Error: Cannot set a permission with an OAuth consumer
```

Bitbucket's own answer, `This API is only accessible with the following authentication types: apppassword, session, api_token`, names two more logins. Neither is one for Terraform: API tokens have [replaced app passwords](https://www.atlassian.com/blog/bitbucket/bitbucket-cloud-enters-phase-2-of-app-password-deprecation), and a session is a browser logged in to bitbucket.org.

A configuration can keep its OAuth consumer for the rest and add an API token for these four. Of the other resources only `bitbucket_user_ssh_key` needs an API token too; [What an OAuth consumer cannot do](https://registry.terraform.io/providers/alserda-nl/bitbucket/latest/docs#what-an-oauth-consumer-cannot-do) lists the smaller limits. A configuration that logs in with an API token for everything needs no second login: its token needs the scopes under [The API token](#the-api-token) besides its others.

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

## The API token

- **Create it** at <https://id.atlassian.com/manage-profile/security/api-tokens>, logged in as the account whose address is the block's `email`.
- **That account needs the admin permission** on each repository or project whose permissions it changes. [Admin on a project](https://support.atlassian.com/bitbucket-cloud/docs/configure-project-permissions-for-users-and-groups/) covers every repository in it, new ones included.
- **Its scopes** are `write:permission:bitbucket` and `delete:permission:bitbucket`, with `read:repository:bitbucket` and `admin:repository:bitbucket` for repositories, and `read:project:bitbucket` and `admin:project:bitbucket` for projects.
- **It lasts [a year at most](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/).** Every plan reads the permissions with it, so once it has expired every plan fails, also one that changes something else. Until there is a new token, `terraform apply -refresh=false` still changes the resources of the other login.

With the token's end date in the configuration, a `check` block warns in every plan of the last 30 days, and fails none:

```terraform
locals {
  # The end date Atlassian shows for the token.
  permissions_token_expires = "2027-06-01T00:00:00Z"
}

check "permissions_token" {
  assert {
    condition     = timecmp(plantimestamp(), timeadd(local.permissions_token_expires, "-720h")) < 0
    error_message = "The API token that manages the permissions expires on ${local.permissions_token_expires}. Replace it."
  }
}
```

## Before the first apply

- **It may send e-mails.** According to [an open Atlassian issue](https://jira.atlassian.com/browse/BCLOUD-24211), Bitbucket e-mails everyone with access to a repository each time a group's permission on it is granted or changed through the API. Start with one repository to see what arrives, or grant the permission on the project, which Atlassian names as the way around it.
- **A branch restriction comes after the permission.** Bitbucket refuses a group in `bitbucket_branch_restriction` that may not write to the repository. Take the group's slug from its permission resource, and Terraform grants the permission first, also when the two resources have different logins.

## Permissions that exist already

Bitbucket gives a group [its default permission](https://support.atlassian.com/bitbucket-cloud/docs/organize-workspace-members-into-groups/) on every new repository by itself. `bitbucket_repository_group_permission` takes that permission over, so one apply can make a repository and set a group's permission on it, a lower one too. It also takes over a permission of that level that somebody granted, as Bitbucket's answer does not say which of the two it is.

That includes a permission the configuration granted itself. So rename a `bitbucket_repository_group_permission` with a `moved` block, and leave `create_before_destroy` off it: otherwise the new resource can take over the permission that Terraform then removes with the old one.

A create refuses a group or a user that holds any other explicit permission there already, and names its import id. An `import` block needs no `provider`, as it takes the login of the resource it imports to:

```terraform
import {
  to = bitbucket_repository_group_permission.website_developers
  id = "acme/website/developers"
}
```

## Removing a permission

Terraform removes a permission with the provider block of its last apply, and with whatever login that block has by then. A permission last applied with the first block therefore needs an apply with the second one before it can go:

1. Set its `provider` to `bitbucket.permissions`. Put the resource back first if it is gone from the configuration.
2. Apply. The plan shows no changes, but only an apply writes the new provider block into the state. Atlantis counts such a plan as applied, so comment `atlantis apply` there too; HCP Terraform applies it only in a run of the type [Allow empty apply](https://developer.hashicorp.com/terraform/cloud-docs/workspaces/run/modes-and-options).
3. Remove the resource from the configuration, and apply.

The group or the user is left without an explicit permission. A group does not get its default back, as Bitbucket gives that on a new repository only.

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

Each call passes both:

```terraform
module "website" {
  source = "./modules/repository"

  providers = {
    bitbucket             = bitbucket
    bitbucket.permissions = bitbucket.permissions
  }
}
```
