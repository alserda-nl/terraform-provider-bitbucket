---
page_title: "Provider: Bitbucket"
description: |-
    The Bitbucket provider manages Bitbucket Cloud. It logs in with an API token or an OAuth consumer, and after every create and update it reads the object back until Bitbucket shows it as configured.
---

# Bitbucket Provider

The Bitbucket provider manages Bitbucket Cloud. It logs in with an API token or an OAuth consumer, and after every create and update it reads the object back until Bitbucket shows it as configured.

It is for Bitbucket Cloud only, not Bitbucket Data Center or Server, and needs Terraform 1.11 or later, the first with write-only arguments.

## Example Usage

```terraform
terraform {
  required_providers {
    bitbucket = {
      source = "alserda-nl/bitbucket"
    }
  }
}

# An API token: the Atlassian account's email address and the token. Left out, both are read from
# BITBUCKET_EMAIL and BITBUCKET_API_TOKEN.
provider "bitbucket" {
  email     = "someone@example.com"
  api_token = var.bitbucket_api_token

  # Optional: the workspace of every resource and data source that leaves its own out.
  workspace = "acme"

  # Optional: how many requests the provider sends Bitbucket in a second at most.
  requests_per_second = 8

  # Optional: how long the provider keeps trying while Bitbucket answers nothing but 429.
  rate_limit_timeout = "5m"

  # Optional: how the provider reads an object back after a write.
  verify = {
    interval     = "3s"
    max_attempts = 20
  }
}

# Ephemeral, so a saved plan file holds no token either.
variable "bitbucket_api_token" {
  type      = string
  sensitive = true
  ephemeral = true
}
```

## Logging in

A provider block logs in with one credential:

- **An API token** of an Atlassian account: `email` and `api_token`, or `BITBUCKET_EMAIL` and `BITBUCKET_API_TOKEN`. Create one at <https://id.atlassian.com/manage-profile/security/api-tokens>, with the scopes the configuration's resources and data sources need: each one's page names its scopes, such as `read:workspace:bitbucket` for `bitbucket_workspace`. It lasts [a year at most](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/).
- **An OAuth consumer** of a workspace, which some of Bitbucket's settings pages call an OAuth client: `oauth_client_id` and `oauth_client_secret`, or `BITBUCKET_OAUTH_CLIENT_ID` and `BITBUCKET_OAUTH_CLIENT_SECRET`. The provider gets an access token with the client credentials grant, and a new one when it expires. An `endpoint` on this machine, such as a test server's, also serves the token; with any other endpoint the token comes from <https://bitbucket.org>. It can do less than an API token: see [What an OAuth consumer cannot do](#what-an-oauth-consumer-cannot-do).

The provider block decides the kind of credential: when it sets an argument of one kind, the environment fills in only an argument of that kind the block leaves out, and the other kind's variables are ignored. A block that sets no credential argument takes one whole credential from the environment.

A configuration can log in with both: the guide [Managing permissions](https://registry.terraform.io/providers/alserda-nl/bitbucket/latest/docs/guides/managing-permissions) has one provider block for the permissions and one for everything else.

Without a credential every resource and data source refuses to run. Bitbucket answers a read without a credential as it answers anyone, so a private project would read as missing.

### What an OAuth consumer cannot do

A consumer logs in as an account of its own, not as the person who made it. Bitbucket refuses that account:

- **A change of a permission** on a repository or project, and **every account's SSH keys**, `bitbucket_user_ssh_key`. Both take an API token; with a consumer the plan fails.
- **An exception in a branch restriction.** Bitbucket answers `bots do not have access` to a `bitbucket_branch_restriction` whose `users` hold the consumer's account. So a `push` restriction stops the consumer's own `bitbucket_commit_file`, a later change of the file included: commit it before the restriction is made, or with an API token whose account the restriction excepts.
- **Switching Pipelines on, in some workspaces.** `pipelines_enabled = true` then fails with `Two-step verification must be set up for this user`, which Bitbucket asks of [accounts made since July 2021](https://www.atlassian.com/blog/bitbucket/changes-to-bitbucket-pipelines-due-to-crypto-mining-abuse), existing paid teams aside. An API token can do it when its account is older or has two-step verification.

Atlassian also [warns](https://developer.atlassian.com/cloud/bitbucket/rest/api-group-deployments/#api-repositories-workspace-repo-slug-deploy-keys-post) that any change to a consumer invalidates the deploy keys added with it.

## The workspace

The provider block's `workspace` is the workspace of every resource and data source that leaves its own `workspace` out, so a configuration for one workspace names it once. One that sets its own keeps it, and a fork's `parent` always names its workspace.

A change of the provider block's `workspace` moves no resource that leaves its own out: the plan fails for each one that is in another workspace, with an error that says what to set. A workspace's slug and its UUID count as two workspaces here, so keep the form the state holds.

**Give no resource its `workspace` from a data source that leaves its own out.** The plan replaces such a resource, which deletes the object in Bitbucket, once the provider block's `workspace` changes, or when Terraform reads the data source only during the apply, as with a `depends_on` on something that changes. Leave `workspace` out of both instead.

For two workspaces, write two provider blocks, one of them with an `alias`. A resource or data source chooses that one with `provider = bitbucket.other`, and a module with `providers = { bitbucket = bitbucket.other }`. One that chooses none takes the block without an alias, and its new objects are made in that block's workspace.

## Bitbucket's rate limits

Bitbucket answers 429 to a burst of requests, above about 600 a minute, and once an account has spent its hourly allowance, 1,000 to 10,000 requests for repository data ([Atlassian's request limits](https://support.atlassian.com/bitbucket-cloud/docs/api-request-limits/)). The provider deals with both, so `-parallelism` can stay at its default:

- **It sends at most 8 requests a second**, however much Terraform does at once, and so stays under the limit on bursts. Each provider block keeps to a rate of its own, so set a lower `requests_per_second` when something else calls Bitbucket as the same account at the same time, a second provider block included.
- **That costs a small plan time**: 360 requests take at least 45 seconds. Where a plan makes no more than a few hundred, a higher `requests_per_second`, or `0`, is faster, and the provider still waits out a 429.
- **Where Bitbucket allows you more**, set a higher `requests_per_second`, or `0` for no limit. A larger hourly allowance needs no setting: the provider waits only once Bitbucket answers 429.
- **It waits a 429 out.** The provider tries the refused request again until Bitbucket answers it: after about 1 second, then after about twice as long each time, up to about a minute. Its other requests wait meanwhile. A plan that needs more of the allowance than is left slows down to the rate at which it refills, about 17 requests a minute at 1,000 an hour. Refreshing a resource takes one request or a few.
- **It gives up after 5 minutes in which Bitbucket answers nothing but 429**, and the plan or apply fails with Bitbucket's message. `rate_limit_timeout` sets another time, such as `30m` for a run that should wait rather than fail. A resource's `timeouts` count these waits too, also those for another resource's request: left out, they are 5 minutes plus `rate_limit_timeout`. When one ends first, the error is such as `timeouts.create of 2m0s ran out`, and a longer one helps.

A plan or apply that seems to hang may be waiting. With `TF_LOG_PROVIDER=WARN` set before the run, each wait shows as a line with its length and the limit that answered:

- `burst`: set a lower `requests_per_second`, or find out what else calls Bitbucket as the same account.
- `hourly`: let the run go on, or stop it and run it again once the allowance has refilled.

## When Bitbucket gives no answer

A plan reads every object, and the connection of one of its many requests can break, with `connection reset by peer` for instance.

- **A read is tried again**, as after a 500, 502, 503 or 504: at most 3 times, about 0.2, 0.4 and 0.8 seconds after the attempt before. So is the request for an OAuth token. When the last attempt gets no answer either, the plan fails with an error such as `attempt 4: read tcp ...: connection reset by peer`, and no other request is tried again after no answer until Bitbucket answers one.
- **An attempt that gets no answer can take a minute to end**: about 30 seconds when its connection went silent, 60 when Bitbucket keeps the connection but does not answer. A plan that seems to hang may be waiting for one. `TF_LOG_PROVIDER=WARN` shows each such attempt once it ended, also when a later one got its answer.
- **A create, update or delete is not sent again**, as Bitbucket may have done the work or still be doing it: the apply fails with the error. After a create, look in Bitbucket before the next apply. When the object is there, that apply fails for most types and names the import id to use, but it makes a webhook, a pipeline schedule or a known host a second time.

## The log

`TF_LOG_PROVIDER=DEBUG` shows the provider's log. Each attempt of a request to Bitbucket, a token request included, writes a line with its method, path, status, attempt and duration, but never its query, a header or a body; an attempt that got no answer names its error instead of a status. An attempt without an answer, a 429, or a 5xx other than 501 shows at `WARN`, any other at `DEBUG`. One line at `INFO`, `bitbucket client configured`, says which endpoint and OAuth token address the provider calls, how many requests it sends a second at most, how long it waits a 429 out, and which credential it took from where, never a value.

## Reads after a write

Bitbucket can answer with an object's old version, or not at all, for a while after a create or an update. After every write the provider therefore reads the object back until it answers as configured: every `interval`, at most `max_attempts` times, as `verify` sets them, and within the resource's `timeouts`. When the reads run out, the provider warns, names the attributes that did not match, and keeps the configured values in the state; the next plan shows what Bitbucket holds by then. If Bitbucket still does not show a new object at that plan, the plan proposes creating it again: wait and plan again rather than apply it.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `api_token` (String, Sensitive) An API token of that account, with the scopes the configuration's resources need. Read from `BITBUCKET_API_TOKEN` when not set.
- `email` (String) The email address of the Atlassian account whose `api_token` the provider logs in with. Read from `BITBUCKET_EMAIL` when not set.
- `endpoint` (String) The address of Bitbucket's API without `/2.0`, `https://api.bitbucket.org` when not set. When it is on this machine, as a test server's is, the OAuth consumer gets its access token there too; otherwise from https://bitbucket.org. Read from `BITBUCKET_ENDPOINT` when not set.
- `oauth_client_id` (String) An OAuth consumer's key, to log in with instead of an API token. Read from `BITBUCKET_OAUTH_CLIENT_ID` when not set.
- `oauth_client_secret` (String, Sensitive) The OAuth consumer's secret. Read from `BITBUCKET_OAUTH_CLIENT_SECRET` when not set.
- `rate_limit_timeout` (String) How long the provider keeps trying while Bitbucket answers nothing but 429, a duration such as `90s` or `1h`: `5m` when not set, and `0s` to fail at the first 429. Every resource's `timeouts` count these waits too, and are 5 minutes plus this one by default. Read from `BITBUCKET_RATE_LIMIT_TIMEOUT` when not set.
- `requests_per_second` (Number) How many requests the provider sends Bitbucket in a second at most, evenly spaced: a whole number, `8` when not set, and `0` for no limit. Read from `BITBUCKET_REQUESTS_PER_SECOND` when not set.
- `verify` (Attributes) How the provider waits for Bitbucket to show a write. It reads an object back after creating or updating it until it answers as configured, every `interval`, at most `max_attempts` times, and paces its other waits the same way, such as a create sent again while Bitbucket answers 404 for a parent made moments before. Bitbucket can answer with an old version, or not at all, for a while after a write. When the reads run out the provider warns and keeps the configured values in the state. A resource's own `verify` overrides it. (see [below for nested schema](#nestedatt--verify))
- `workspace` (String) The workspace of every resource and data source that leaves its own `workspace` out: its slug, as in bitbucket.org/acme, or its UUID in braces. A plan fails for every resource that takes it and is in another workspace.

<a id="nestedatt--verify"></a>
### Nested Schema for `verify`

Optional:

- `interval` (String) The time between two reads, such as `3s`, the default, or `500ms`.
- `max_attempts` (Number) How many reads at most, 20 by default. With 1, the provider reads once, right after the write, and never waits.
