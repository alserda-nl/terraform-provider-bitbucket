---
name: migrate-from-drfaust92
description: Use when a Terraform configuration should move from the DrFaust92/bitbucket provider to alserda-nl/bitbucket, all of it or a part, or when the plan of such a migration shows objects to add, change, replace or destroy.
---

# Migrate from DrFaust92/bitbucket

alserda-nl/bitbucket takes over the state entries that DrFaust92/bitbucket wrote, so a migration makes nothing again in Bitbucket. A repository that a plan destroys is gone with its history: no step is ready before its plan shows 0 to destroy, and 0 to add but for the one create the migration guide expects.

## Read first

Read the first two guides before you edit, and take no name or argument from memory:

| File | Holds |
|---|---|
| `${CLAUDE_PLUGIN_ROOT}/docs/guides/migrating-from-drfaust92.md` | what moves, what stays, how to hand a resource over, what a plan may show |
| `${CLAUDE_PLUGIN_ROOT}/docs/guides/configuration-changes-from-drfaust92.md` | what to rewrite, type by type |
| `${CLAUDE_PLUGIN_ROOT}/docs/guides/differences-from-drfaust92.md` | what behaves differently, for a plan you cannot explain |
| `${CLAUDE_PLUGIN_ROOT}/docs/index.md` | the provider block and how to log in |
| `${CLAUDE_PLUGIN_ROOT}/docs/resources/` and `docs/data-sources/` | one page per type, without the `bitbucket_`: its arguments, its import id and the scopes an API token needs |

## Who runs what

- **You** edit the configuration and run `terraform version`, `fmt`, `init`, `validate`, `plan`, `providers` and `state list`, and no other `terraform` command.
- **The user** runs everything that writes to Bitbucket or to the state: `apply`, `destroy`, `import`, `refresh`, `taint`, `force-unlock` and `state replace-provider`, for example. Give the exact command, also when they ask you to run it.
- **The user** sets the credentials, in the terminal that starts Claude Code. Name the variables the provider reads and the scopes its token needs. Check a variable by its name only: `env | cut -d= -f1 | grep BITBUCKET`.
- **Secrets stay out of the conversation.** A state file and the output of `terraform show`, `output`, `state show` and `state pull` hold them in clear text: open none and ask for none. Ask before you open a `*.tfvars` file.
- **Where Terraform runs only in a pipeline**, each step is a pull request of its own, and the user gives you the plans the pipeline posts, first the one of the configuration as it is. What makes the pipeline apply is theirs too: a merge, a push to the main branch, an approval or a comment. Without a state you can still check your edits: `terraform init -backend=false`, then `terraform validate`.

## Steps

1. **Take stock.** `terraform version` must be 1.11 or later. List the `bitbucket_` resources and data sources of every module, each module's `required_providers`, DrFaust92/bitbucket's release in `.terraform.lock.hcl`, and `terraform state list`. Ask the user which plan command they use here, with its var files or workspace, and use it for every plan. Ask too whether another state uses these modules: each state plans and applies a step before the next step starts.
2. **Plan it as it is**, with DrFaust92/bitbucket still in place. The user applies or settles what the plan shows, as it would hide in the migration's plan. A change that is back after their apply is one DrFaust92/bitbucket shows on every plan: name it in your proposal and go on.
3. **Propose the steps** in one message, and wait for the answer. Say which resources move and under which name, and which stay. Then ask for the two choices the user has not made yet:
   - one module or type at a time (your proposal), or everything at once;
   - for a type that keeps its name, the provider switch at the same address (your proposal), or a `moved` block to a new address, which shows each move in the plan.
4. **Rewrite one step**, as the guides say:
   - Pin DrFaust92/bitbucket at the release in the lock file; without a lock file, ask which release applied last.
   - Each module with a resource that moves names the provider in its own `required_providers`. A module from a registry or another repository changes there, never in its copy under `.terraform/modules/`: until it has, its resources stay with DrFaust92/bitbucket.
   - Follow every reference to what moves: outputs, `depends_on`, `ignore_changes`, `moved` and `import` blocks, and expressions that read `id` or a renamed attribute.
   - A `dynamic` block becomes a `for` expression where the guide turns the block into an attribute.
   - Change nothing else, so the plan shows only the migration.
   - Run `terraform init`, without `-upgrade`, and `terraform validate`. An `init` that asks for `-upgrade` means a pin differs from the lock file: correct the pin.
5. **Plan the step and account for every object in it**, as the next section says. Correct the configuration and plan again until each one is accounted for.
6. **Hand it over.** Tell the user:
   - which files changed, and each argument you set to Bitbucket's value, with the value it had;
   - each expected update and what it changes in Bitbucket;
   - the command to apply and the counts it must show: at other counts they answer `no` and send you the output.

   A provider switch needs its apply too, though its plan shows no changes: only the apply writes this provider into the state. Atlantis and HCP Terraform need an extra step for it, which the migration guide names. Ask for the apply's last line, then plan again: only a plan without changes starts the next step.
7. **Finish** when everything that can move has moved: this provider becomes `bitbucket` and the second name goes, as the migration guide says. What has no counterpart keeps DrFaust92/bitbucket under another name. Without such a type, DrFaust92/bitbucket goes once `terraform providers` no longer lists it under `Providers required by state`.

## Read the plan

Write each plan to a file outside the repository, and list its objects:

```sh
terraform plan -no-color -input=false > /tmp/step.plan 2>&1
grep -E '^  # |^Plan:|^No changes|^Changes to Outputs|^Error|^Warning' /tmp/step.plan
```

A line that says only `has moved to` is right. For every other one, read the object's whole block in the file:

| The plan shows | It means | Do |
|---|---|---|
| an update the migration guide expects | the two providers' defaults or old bugs differ | hand it over, and name the argument that keeps the old value if there is one |
| any other update | the configuration differs from what Bitbucket holds | set the argument to the value left of `->`, or leave it out where its line starts with `+` |
| `must be replaced` | an argument that identifies the object differs; the plan marks it `# forces replacement` | correct that argument |
| `will be created`, without `(moved from ...)` and at an address the state does not have | no state entry reaches it | add the `moved` block, or correct its `from` |
| any other `will be created` | the create the migration guide expects, or this provider did not find the object in Bitbucket | tell the user which, and wait for their answer |
| `will be destroyed` | a state entry has no resource | add the `moved` block, or correct its `from` |
| an output that changes | its expression read an `id` or a renamed attribute | rewrite it to give the old value |
| an error that names a state entry | this provider cannot convert it, and the state keeps it | leave the resource with DrFaust92/bitbucket and show the user the error |

A line you cannot account for goes to the user, with what you tried. `-target`, `-refresh=false`, a deleted resource block, or an `ignore_changes` the migration guide does not name only hides it.
