---
page_title: "Differences from DrFaust92/bitbucket"
description: |-
  What this provider does differently from the DrFaust92/bitbucket provider, beyond the configuration changes.
---

# Differences from DrFaust92/bitbucket

What this provider does differently from DrFaust92/bitbucket 2.57.1, compared from both providers' code, beyond the names and arguments that **Configuration changes from DrFaust92/bitbucket** lists.

## On every resource

- **Each write is read back until Bitbucket shows it**, as `verify` and the resource's `timeouts` set, because Bitbucket can answer with an object's old version for a while after a write. DrFaust92/bitbucket waits a fixed five seconds after making a deployment variable.
- **Bitbucket's rate limits need no `-parallelism=1`.** The provider sends at most 8 requests a second, as `requests_per_second` sets, and waits out a 429 Bitbucket answers all the same, for as long as `rate_limit_timeout` sets.
- **Values Bitbucket refuses fail at plan time** where the provider can tell, rather than with Bitbucket's error at apply: names, branch patterns, accounts' UUIDs, key sizes and the like. Each resource's page names its checks.
- **A create that finds its object there already stops with the import id**, rather than taking the object over or failing on Bitbucket's own error: a permission other than a group's default on a repository, a deploy key, a user's SSH key, a Pipelines key pair, a list of default reviewers that holds reviewers.
- **The provider block can name the workspace**, for every resource and data source that leaves its own `workspace` out. DrFaust92/bitbucket takes it on each of them.

## Types DrFaust92/bitbucket does not have

- `bitbucket_branch` makes a branch, from a commit or another branch.

## Type by type

### `bitbucket_repository`

- **A repository just made stays in the state.** Bitbucket can answer 404 for a new repository, which the provider reads again; DrFaust92/bitbucket takes a 404 as a repository that is gone, also right after its create.
- **A repository is found by its UUID once it is in the state**, where DrFaust92/bitbucket finds it by a slug it computes from the name, which is not always the one Bitbucket made.
- **`has_issues` and `has_wiki` show no change on every plan:** Bitbucket keeps neither, and DrFaust92/bitbucket reads them back as `false`.
- **`scm = "hg"` fails at plan time**; Bitbucket keeps no other system than git.

### `bitbucket_forked_repository`

- **A new fork without `fork_policy` keeps its parent's.** DrFaust92/bitbucket sends `allow_forks`, which Bitbucket refuses for a fork of a repository that has `no_public_forks`.

### `bitbucket_repository_branching_model` and `bitbucket_project_branching_model`

- **`production = { enabled = false }` turns production off.** DrFaust92/bitbucket leaves `enabled` out when it is `false`, and Bitbucket keeps what a write leaves out.
- **Removing the resource puts Bitbucket's default model back.** DrFaust92/bitbucket's delete sends a write without a body, which changes nothing.
- **A repository that follows its project's model gets its own**, so the model the configuration sets is the one that applies.
- **`default_branch_deletion` can be set on a project's model**, which DrFaust92/bitbucket's project model does not have.

### `bitbucket_branch_restriction`

- **Changing `kind` replaces the restriction**, as Bitbucket refuses to change a kind; DrFaust92/bitbucket changes it in place.

### `bitbucket_commit_file`

- **A change made to the file outside Terraform shows in the plan:** the provider reads the file on its branch, where DrFaust92/bitbucket reads it at the commit it made.
- **Import works**, with `workspace/repository/branch/path`. DrFaust92/bitbucket's import keeps the id as it is, and its read then has no repository or file to read.

### `bitbucket_webhook` and `bitbucket_workspace_webhook`

- **Certificate checks are on by default**, as in Bitbucket; DrFaust92/bitbucket's default turns them off.
- **A secret set outside Terraform stays** when the configuration has none. DrFaust92/bitbucket then sends an empty secret, which removes it.
- **`events` takes every event Bitbucket lists**, such as `pullrequest:push`, which DrFaust92/bitbucket's fixed list refuses.
- **A secret over 128 bytes fails at plan time**, as Bitbucket counts the bytes of its UTF-8, not its characters.

### `bitbucket_deployment_environment`

- **A create takes over a hidden environment of the same slug and type.** Bitbucket adds hidden Test, Staging and Production environments to a repository whose Pipelines is switched on, and refuses another environment with their slug; the provider renames the hidden one to the configured name and keeps its UUID.

### The variables

- **A changed `environment` or `workspace` replaces a deployment or workspace variable.** DrFaust92/bitbucket changes it in place, through the new environment or workspace, which does not have it.

### `bitbucket_pipeline_schedule`

- **`enabled = false` makes a disabled schedule.** DrFaust92/bitbucket never sends `enabled = false`, and Bitbucket enables a schedule unless told otherwise.
- **`ref_type = "tag"` fails at plan time**, where DrFaust92/bitbucket sends it and Bitbucket refuses it, and the cron pattern is checked at plan time.

### `bitbucket_deploy_key`

- **Changing `label` replaces the key**, as Bitbucket changes no deploy key; DrFaust92/bitbucket changes it in place.
- **An RSA key under 2048 bits fails at plan time**, as Bitbucket refuses it.

### `bitbucket_pipeline_ssh_key_pair`

- **A repository's existing key pair is not replaced:** the create stops with the import id, where DrFaust92/bitbucket's create is the same write as its update, which replaces the pair.
- **`public_key` may be left out**, and is checked against the private key when given.

### `bitbucket_group`

- **No `permission` or `auto_add`**: Bitbucket refuses every permission and `auto_add = true`, so a move drops both from the state.
- **`email_forwarding_disabled` is set in the apply that creates the group**, by an update after the create, which takes only the name; DrFaust92/bitbucket's create sends only the name.
- **A rename keeps the group in the state**, at the new slug the update answers, and a group deleted outside Terraform plans to be created again, as Bitbucket answers the read of a group that is gone with 400, not 404.
- **A create does not take over a group of the same name**: it stops with the import id.

### `bitbucket_group_membership`

- **A member removed outside Terraform plans to be added again.** DrFaust92/bitbucket 2.51.0 and 2.52.0 stop with an error instead.
- **`uuid` is checked at plan time**: a UUID in braces, in lowercase, as Bitbucket answers it, without which DrFaust92/bitbucket's read finds no member.
- **A create does not take over a member the group has**: it stops with the import id, where Bitbucket answers 409.
- **Removing a member of a group that is gone is no error.**
- **`slug` stays empty and is deprecated**, as DrFaust92/bitbucket never sets it.

### The permissions

- **A create does not take over a permission granted outside Terraform:** it stops with the import id, unless it is a group's permission on a repository and equals the group's default, which Bitbucket gives the group on each new repository. DrFaust92/bitbucket's create is the same write as its update, which replaces any permission.
- **A change with an OAuth consumer fails at plan time**, as Bitbucket refuses it; with DrFaust92/bitbucket the apply fails. The guide [Managing permissions](https://registry.terraform.io/providers/alserda-nl/bitbucket/latest/docs/guides/managing-permissions) has a configuration with both logins.

### `bitbucket_workspace_pipeline_runner` and `bitbucket_repository_pipeline_runner`

- **A runner is imported, never created**, as Bitbucket gives a runner's OAuth client secret only in the create's answer and the provider keeps no secret in state. DrFaust92/bitbucket's `bitbucket_pipeline_runner` creates runners and keeps the secret in its state.
- **A runner deleted outside Terraform, or with its repository, is not made again:** the plan fails and says how to import one made in Bitbucket. DrFaust92/bitbucket makes a new runner, with a new OAuth client.
- **Labels are checked at plan time:** the set needs `self.hosted` and one platform label, as Bitbucket adds them, and a custom label Bitbucket refuses fails there. DrFaust92/bitbucket sends the labels as given, and a set without Bitbucket's own shows a change on every plan.
- **A changed `workspace` or `repository` fails at plan time**, as it takes a new runner; DrFaust92/bitbucket replaces the runner.

### `bitbucket_pipeline_ssh_known_host`

- **`key_type` is checked against the key** at plan time, and `bitbucket.org` and `github.com`, whose host keys Bitbucket sets itself, fail there in any spelling.

## Data sources

- **`data.bitbucket_webhook_events`, `data.bitbucket_pipeline_oidc_config` and `data.bitbucket_pipeline_oidc_config_keys` work with any credential**: they call Bitbucket without one, as these answers need none. DrFaust92/bitbucket sends its credential, which Bitbucket refuses there for an API token.
- **A failed read fails.** DrFaust92/bitbucket's OpenID Connect data sources fail only on a 404 or a server error, and otherwise keep Bitbucket's error document as the configuration or the keys; its current user's email addresses are read without a check of the answer.
- **Every page is read**: DrFaust92/bitbucket reads one page of webhook events and one of the current user's email addresses.
- **`data.bitbucket_workspace_members`' `display_name` holds the display name**, which DrFaust92/bitbucket puts in `username`, and `emails` limits the members to the accounts with those addresses.
- **`data.bitbucket_groups` holds each group's members**, for which DrFaust92/bitbucket reads one group at a time in `data.bitbucket_group_members`.
- **`data.bitbucket_pipeline_oidc_config` adds `issuer` and `jwks_uri`**, and `data.bitbucket_current_user` and `data.bitbucket_user` add `account_id` and `nickname`.
