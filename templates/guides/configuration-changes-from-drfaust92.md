---
page_title: "Configuration changes from DrFaust92/bitbucket"
description: |-
  What a configuration written for the DrFaust92/bitbucket provider changes to run with this one.
---

# Configuration changes from DrFaust92/bitbucket

What a configuration written for DrFaust92/bitbucket 2.57.1 changes to run with this provider, compared from both providers' schemas. Most of it keeps working: the changes follow the names Bitbucket's API gives an object or a field. **Migrating from DrFaust92/bitbucket** says how the state moves, and each resource's and data source's page has the details.

## The provider block

| DrFaust92/bitbucket | This provider |
|---|---|
| `username`, `BITBUCKET_USERNAME` | `email`, `BITBUCKET_EMAIL` |
| `password`, `BITBUCKET_PASSWORD` | `api_token`, `BITBUCKET_API_TOKEN` |
| `oauth_client_id` and `oauth_client_secret`, and their variables | the same |
| `oauth_token`, `BITBUCKET_OAUTH_TOKEN`, `BITBUCKET_ACCESS_TOKEN` | none: an API token or an OAuth consumer logs in |
| `api_url`, `BITBUCKET_API_URL` | `endpoint`, `BITBUCKET_ENDPOINT` |
| `max_retries`, `BITBUCKET_MAX_RETRIES` | `rate_limit_timeout`, `BITBUCKET_RATE_LIMIT_TIMEOUT`: how long to try again after a 429 instead of how often; the default, `5m`, lasts at least as long as a `max_retries` of 30 |
| `timeout`, `BITBUCKET_TIMEOUT` | none |
| none | `workspace`, for every resource and data source that leaves its own out |

## Renamed types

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
| `data.bitbucket_hook_types` | `data.bitbucket_webhook_events` |

## On every resource

- **`workspace` names the workspace**, by its slug or its UUID in braces, in lowercase: capitals are an error. It can be left out where the provider block sets it. DrFaust92/bitbucket calls it `owner` on `bitbucket_branch_restriction`, `bitbucket_branching_model`, `bitbucket_default_reviewers`, `bitbucket_forked_repository`, `bitbucket_hook`, `bitbucket_project` and `bitbucket_repository`.
- **`repository` is the repository's slug.** DrFaust92/bitbucket calls it `repo_slug` on `bitbucket_commit_file`, `bitbucket_repository_group_permission` and `bitbucket_repository_user_permission`, and its `bitbucket_deployment` and `bitbucket_repository_variable` take one `workspace/slug` string as `repository`, which here is `workspace` and `repository`.
- **`project_key` is the project's key**, where DrFaust92/bitbucket's `bitbucket_project_branching_model` and `bitbucket_project_default_reviewers` have `project`.
- **No `id`**, but on `bitbucket_branch_restriction`, where it is a number, and `data.bitbucket_workspace`. An expression that read another `id` reads the attribute that holds what it held:
  - `uuid` on `bitbucket_deployment_variable`, `bitbucket_webhook`, `bitbucket_workspace_webhook`, `data.bitbucket_current_user` and `data.bitbucket_user`, whose `id` was that UUID, and on `bitbucket_deployment_environment`, `bitbucket_pipeline_schedule`, `bitbucket_pipeline_ssh_known_host`, `bitbucket_repository_pipeline_runner`, `bitbucket_user_ssh_key`, `bitbucket_workspace_pipeline_runner` and `bitbucket_workspace_variable`, whose `id` ended in it;
  - `key` on `bitbucket_repository_variable`, and `key_id` on `bitbucket_deploy_key`;
  - `workspace` on `data.bitbucket_groups`, `data.bitbucket_pipeline_oidc_config`, `data.bitbucket_pipeline_oidc_config_keys` and `data.bitbucket_workspace_members`, and `subject_type` on `data.bitbucket_webhook_events`;
  - the arguments themselves elsewhere, as those `id`s joined them, such as `workspace/slug` for a repository.
- **DrFaust92/bitbucket's blocks are attributes**, written with `=`, as the types below show.

## Type by type

### `bitbucket_project` and `bitbucket_repository`

- `link { avatar { href = "..." } }` becomes `avatar = "..."`.
- `bitbucket_repository` has no `mainbranch`, and `scm` takes `git` only.
- Delete `has_issues` and `has_wiki` from a `bitbucket_repository`: they are accepted, do nothing and warn, as Bitbucket keeps neither.

### `bitbucket_forked_repository`

- `parent = { owner = "acme", slug = "web" }` becomes `parent = { workspace = "acme", repository = "web" }`.
- `slug` is read-only: Bitbucket makes it from the name.
- `link { avatar { href = "..." } }` becomes `avatar = "..."`, and `has_issues` and `has_wiki` can go, as on `bitbucket_repository`.

### The variables

- `value_wo_version` is a number on `bitbucket_repository_variable`, `bitbucket_deployment_variable` and `bitbucket_workspace_variable`, where DrFaust92/bitbucket takes a string: `"2"` converts, `"v2"` fails.
- `bitbucket_repository_variable`'s `repository = "acme/web"` becomes `workspace = "acme"` and `repository = "web"`.
- `bitbucket_deployment_variable`'s `deployment`, the environment's `id`, becomes `workspace`, `repository` and `environment`, the environment's `uuid`.

### `bitbucket_deployment_environment`, DrFaust92/bitbucket's `bitbucket_deployment`

- `repository = "acme/web"` becomes `workspace = "acme"` and `repository = "web"`.
- `stage` becomes `environment_type`, the field's name in Bitbucket's API.
- `restrictions { admin_only = true }` becomes `restrictions = { admin_only = true }`.

### `bitbucket_repository_branching_model` and `bitbucket_project_branching_model`

- `development { ... }` and `production { ... }` become `development = { ... }` and `production = { ... }`, and the `branch_type` blocks a set: `branch_type = [{ kind = "feature", prefix = "feature/" }, ...]`.
- Delete `branch_does_not_exist`: it is accepted, does nothing and warns, as Bitbucket ignores it. `is_valid` is not read.

### `bitbucket_branch_restriction`

- `users` takes accounts' UUIDs in braces, not usernames.
- `groups { owner = "acme", slug = "..." }` blocks become `groups = ["..."]`, the groups' slugs: Bitbucket ignores a group's owner.

### `bitbucket_commit_file`

- `filename` becomes `path`, as Bitbucket's API calls it.
- `commit_author` and `commit_message` may be left out.

### `bitbucket_webhook` and `bitbucket_workspace_webhook`

- `skip_cert_verification` defaults to `false`, where DrFaust92/bitbucket's default is `true`: set `skip_cert_verification = true` to keep a webhook's certificate checks off.
- `description` may be left out.
- `secret_wo_version` is a number.

### The default reviewers and user permissions

- `bitbucket_repository_default_reviewers` and `bitbucket_project_default_reviewers` take the reviewers' UUIDs in braces.
- `bitbucket_repository_user_permission` and `bitbucket_project_user_permission` take `user_id` as a UUID in braces, and no `permission = "none"`: removing the resource removes the permission.

### `bitbucket_group` and `bitbucket_group_membership`

- `bitbucket_group` has no `permission` or `auto_add`, as Bitbucket refuses every permission and `auto_add = true`: delete both, also from a `lifecycle` block's `ignore_changes`.
- `bitbucket_group_membership` takes `uuid` as a UUID in braces, in lowercase.

### `bitbucket_deploy_key`, `bitbucket_pipeline_ssh_key_pair` and `bitbucket_user_ssh_key`

- `bitbucket_deploy_key` and `bitbucket_user_ssh_key` require `key`. A deploy key's `key_id` is a number.
- `bitbucket_user_ssh_key` takes `user` as a UUID in braces, and `expires_on` can be set.
- `bitbucket_pipeline_ssh_key_pair`'s `private_key_wo_version` is a number, and `public_key` may be left out: the provider derives it from the private key.

### `bitbucket_workspace_pipeline_runner` and `bitbucket_repository_pipeline_runner`, DrFaust92/bitbucket's `bitbucket_pipeline_runner`

- A runner is imported, not created: a configuration of a new runner fails at plan time and says how to import one made in Bitbucket.
- `labels` holds the whole set, `self.hosted` and one platform label such as `linux` included, as Bitbucket adds them to every runner.
- `oauth_client_secret`, `oauth_token_endpoint`, `oauth_audience`, `status` and `cordoned` are not read; `oauth_client_id` is.

### `bitbucket_pipeline_schedule`

- The `target` and `selector` blocks become `target = { ref_name = "main", ref_type = "branch", selector = { type = "custom", pattern = "nightly" } }`.
- `ref_type` takes `branch` only, and `selector`'s `type` is required, its `pattern` optional.

### `bitbucket_pipeline_ssh_known_host`

- `hostname` is required.
- `public_key { key_type = "...", key = "..." }` becomes `public_key = { key_type = "...", key = "..." }`.

## Data sources

- `data.bitbucket_webhook_events`, DrFaust92/bitbucket's `data.bitbucket_hook_types`, lists the events as `events`, not `hook_types`.
- `data.bitbucket_user` requires `uuid`, and has no `username`. Its `display_name` is read-only, and setting it warns.
- `data.bitbucket_workspace_members`' members carry `uuid`, `account_id`, `display_name`, `nickname` and `email`, and no `username`.
- `data.bitbucket_groups`' groups carry their `members` too, and a group without default access has a null `permission`, not an empty one.
- `data.bitbucket_groups` takes the place of `data.bitbucket_group` and `data.bitbucket_group_members`: pick the group by its `slug`.
- `data.bitbucket_pipeline_oidc_config_keys`' `keys` are not sensitive, as anyone can read them; an output marked `sensitive` keeps working.
- No counterpart yet: `data.bitbucket_deployment`, `data.bitbucket_deployments`, `data.bitbucket_file`, `data.bitbucket_ip_ranges`, `data.bitbucket_project` and `data.bitbucket_repository`.
