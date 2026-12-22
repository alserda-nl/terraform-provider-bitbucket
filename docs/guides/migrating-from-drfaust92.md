---
page_title: "Migrating from DrFaust92/bitbucket"
description: |-
  How a configuration moves from the DrFaust92/bitbucket provider to this one without making anything again in Bitbucket.
---

# Migrating from DrFaust92/bitbucket

This provider takes over the state of the community provider `DrFaust92/bitbucket`, so a configuration moves to it without making anything again in Bitbucket. Terraform hands each resource's state entry to this provider, which converts it. The tests convert state written by DrFaust92/bitbucket 2.51.0, 2.52.0 and 2.57.0, each of the three ways below.

Two more guides go with this one: **Configuration changes from DrFaust92/bitbucket** lists what a configuration rewrites, type by type, and **Differences from DrFaust92/bitbucket** what behaves differently once it has moved.

## With Claude Code

This provider's repository holds a skill for [Claude Code](https://code.claude.com/docs) that follows these guides. It rewrites the configuration a step at a time, runs `terraform plan` and checks what the plan shows. It never applies, and never changes the state: that stays with you. In Claude Code 2.1.275 or later, in the configuration's folder:

```text
/plugin install bitbucket --marketplace alserda-nl/terraform-provider-bitbucket
/bitbucket:migrate-from-drfaust92
```

## What moves

These resource types keep their name: `bitbucket_branch_restriction`, `bitbucket_commit_file`, `bitbucket_deploy_key`, `bitbucket_deployment_variable`, `bitbucket_forked_repository`, `bitbucket_group`, `bitbucket_group_membership`, `bitbucket_pipeline_schedule`, `bitbucket_pipeline_ssh_known_host`, `bitbucket_project`, `bitbucket_project_branching_model`, `bitbucket_project_default_reviewers`, `bitbucket_project_group_permission`, `bitbucket_project_user_permission`, `bitbucket_repository`, `bitbucket_repository_group_permission`, `bitbucket_repository_user_permission`, `bitbucket_repository_variable` and `bitbucket_workspace_variable`.

These have a new name, after the object's name in Bitbucket's API, and move with a `moved` block; `bitbucket_pipeline_runner` splits in two by where the runner is:

| DrFaust92/bitbucket | This provider |
|---|---|
| `bitbucket_branching_model` | `bitbucket_repository_branching_model` |
| `bitbucket_default_reviewers` | `bitbucket_repository_default_reviewers` |
| `bitbucket_deployment` | `bitbucket_deployment_environment` |
| `bitbucket_hook` | `bitbucket_webhook` |
| `bitbucket_pipeline_runner` without `repository` | `bitbucket_workspace_pipeline_runner` |
| `bitbucket_pipeline_runner` with `repository` | `bitbucket_repository_pipeline_runner` |
| `bitbucket_pipeline_ssh_key` | `bitbucket_pipeline_ssh_key_pair` |
| `bitbucket_ssh_key` | `bitbucket_user_ssh_key` |
| `bitbucket_workspace_hook` | `bitbucket_workspace_webhook` |

A `moved` block into the other runner type fails and names the right one. DrFaust92/bitbucket 2.51.0 and 2.52.0 have no `bitbucket_pipeline_runner`, so the tests convert its state from 2.57.0 only.

Groups and memberships move from any workspace, but a workspace administered at admin.atlassian.com, whose groups are managed in Atlassian Administration, refuses every change to them from either provider.

These do not move yet:

- **`bitbucket_gpg_key`**: this provider has no such type yet. It stays with DrFaust92/bitbucket, which runs next to this provider.

Data sources hold no state: they move with the configuration's other changes. Nine of DrFaust92/bitbucket's data sources have no counterpart yet; the configuration changes name them.

## Before the move

- This provider needs Terraform 1.11 or later.
- Plan with DrFaust92/bitbucket first and apply what it shows, so the plan of the move shows only what the move does. A change that is back after every apply, such as `has_wiki = true` or a schedule's `enabled = false`, is one DrFaust92/bitbucket never settles: note it and go on.
- Rewrite the provider block and each resource as **Configuration changes from DrFaust92/bitbucket** says. `username` and `password` become `email` and `api_token`, or `BITBUCKET_EMAIL` and `BITBUCKET_API_TOKEN`; an OAuth consumer keeps its arguments and environment variables.
- The API token DrFaust92/bitbucket logs in with works here too, when it has the scopes each resource's page names.
- Set `workspace` in this provider's block if you like, in the form the `owner` and `workspace` lines have it, slug or UUID: a resource or data source in that workspace then needs none of its own, and those lines can go.

## Three ways to hand a resource over

Terraform stores each resource in the state with its provider's address. Once the configuration gives a resource this provider, Terraform hands DrFaust92/bitbucket's entry to this provider, which converts it, in any of these three ways:

- **A provider switch**: the resource keeps its address and gets this provider. For a type that keeps its name nothing else is needed: DrFaust92/bitbucket writes every entry at schema version 0, and this provider converts it as an upgrade to its own version. The plan shows no change for it; apply it all the same, as only an apply writes this provider into the state. Atlantis counts such a plan as applied, so comment `atlantis apply` there too; HCP Terraform applies it only in a run of the type [Allow empty apply](https://developer.hashicorp.com/terraform/cloud-docs/workspaces/run/modes-and-options).
- **A `moved` block** from DrFaust92/bitbucket's address to the new one. A renamed type moves this way only, as a switch keeps the type's name. For a type that keeps its name a `moved` block is optional, needs a new address, and shows each move in the plan.
- **`terraform state replace-provider registry.terraform.io/drfaust92/bitbucket registry.terraform.io/alserda-nl/bitbucket`** gives every entry in the state this provider before the plan converts them. Use it only when the whole state moves: it also hands over the types this provider does not have.

### Everything at once

Point the local name `bitbucket` at this provider, and keep DrFaust92/bitbucket under another name, at the release in use, while the state holds its entries:

```terraform
terraform {
  required_providers {
    bitbucket = {
      source = "alserda-nl/bitbucket"
    }
    drfaust92 = {
      source  = "DrFaust92/bitbucket"
      version = "2.57.1"
    }
  }
}
```

A resource whose type keeps its name switches as it is. A renamed type gets a `moved` block:

```terraform
moved {
  from = bitbucket_deployment.production
  to   = bitbucket_deployment_environment.production
}

resource "bitbucket_deployment_environment" "production" {
  workspace        = "acme"
  repository       = "web"
  name             = "Production"
  environment_type = "Production"
}
```

A resource that stays with DrFaust92/bitbucket, such as a GPG key, sets `provider = drfaust92`.

### One resource at a time

Keep DrFaust92/bitbucket as `bitbucket`, add this provider under a second local name, and give each resource that moves `provider` with that name:

```terraform
terraform {
  required_providers {
    bitbucket = {
      source  = "DrFaust92/bitbucket"
      version = "2.57.1"
    }
    bitbucket2 = {
      source = "alserda-nl/bitbucket"
    }
  }
}

provider "bitbucket2" {}

resource "bitbucket_repository" "web" {
  provider = bitbucket2

  workspace = "acme"
  name      = "web"
}
```

A renamed type sets `provider` too, with its `moved` block. Each module with a resource that moves names this provider in its own `required_providers` too, and a `moved` block inside a module moves the resource in every instance of that module.

Move a resource together with the resources that read its `id`, such as a deployment environment and its variables: this provider's types have no `id`.

When the last resource has moved, `bitbucket` gets this provider's source, and the second local name, the `provider` arguments and DrFaust92/bitbucket go. The state stores a provider by its address, not by its local name, so that plans no change.

## Check the plan

The plan of a move shows 0 to add and 0 to destroy, but for one create: a `bitbucket_repository_branching_model` of a repository that follows its project's branching model. The plan warns about it, and the apply gives the repository a model of its own.

- **Another resource to add** has no `moved` block that names its old address, or this provider did not find its object in Bitbucket: check that the object still exists and that the credential's account can see it.
- **A resource to replace** differs from the state in an argument whose change makes a new object, such as `workspace` or `repository`: correct the configuration, as the apply would make the object again.
- **An entry this provider cannot convert** stops the plan with an error that names it, and the state keeps the entry as it was.

These updates are expected in the first plan, and change something in Bitbucket:

- **A `bitbucket_webhook` or `bitbucket_workspace_webhook` without `skip_cert_verification`** plans an update that turns its certificate checks on: DrFaust92/bitbucket's default is `true`, this provider's `false`. Set `skip_cert_verification = true` to keep them off.
- **A `bitbucket_pipeline_schedule` with `enabled = false`** plans an update that disables it. DrFaust92/bitbucket never sends `enabled = false`, so such a schedule runs, and its own plans show the same change.
- **A branching model with `production = { enabled = false }`** plans an update that turns production off, where it is on in Bitbucket. DrFaust92/bitbucket leaves that `false` out as well, and its own plans show the same change.
- **A `bitbucket_commit_file` whose file was edited on its branch** plans an update that commits the configuration's `content` over those edits: this provider reads the file on its branch, DrFaust92/bitbucket at the commit it made. To keep the edits, set `content` to what the branch holds, or add `content` to the resource's `ignore_changes`.
- **A `bitbucket_repository` or `bitbucket_forked_repository` with `website`**, in a state of a DrFaust92/bitbucket release before 2.54.0, plans an update that sets it, as those releases never send it.

And these change nothing there:

- **A project or repository with an `avatar`** sends the same picture once more, as DrFaust92/bitbucket's state holds Bitbucket's address of the picture.
- **A resource that sets `has_issues`, `has_wiki` or `branch_does_not_exist`**, which do nothing, plans an update that writes them into the state. Delete them and it plans none.

## Import ids

Several resources take other import ids than DrFaust92/bitbucket's: the permissions, for one, separate the parts with `/` where DrFaust92/bitbucket uses colons. Each resource's page gives the form it takes.
