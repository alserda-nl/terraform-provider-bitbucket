---
name: migrate-from-drfaust92
description: Use when a Terraform configuration should move from the DrFaust92/bitbucket provider to alserda-nl/bitbucket, all of it or a part, or when the plan of such a migration shows objects to add, change, replace or destroy.
---

# Migrate from DrFaust92/bitbucket

alserda-nl/bitbucket takes over the state entries that DrFaust92/bitbucket wrote, so a migration makes nothing again in Bitbucket. You rewrite the configuration and run the plan, the plan proves the step, and the user applies it. A repository that a plan destroys is gone with its history: no step is ready before its plan shows 0 to add and 0 to destroy.

## Read first

Every name and argument is in the provider's guides. Read the first two before you edit, and take nothing from memory:

| File | Holds |
|---|---|
| `${CLAUDE_PLUGIN_ROOT}/docs/guides/migrating-from-drfaust92.md` | what moves, what stays, how to hand a resource over, what a plan may show |
| `${CLAUDE_PLUGIN_ROOT}/docs/guides/configuration-changes-from-drfaust92.md` | what to rewrite, type by type |
| `${CLAUDE_PLUGIN_ROOT}/docs/guides/differences-from-drfaust92.md` | what behaves differently, for a plan you cannot explain |
| `${CLAUDE_PLUGIN_ROOT}/docs/resources/` | one page per type, without the `bitbucket_`: its arguments and import id |

## Who runs what

- **You** edit the configuration and run `terraform version`, `init`, `validate`, `plan`, `providers` and `state list`.
- **The user** runs everything that writes to Bitbucket or to the state: `apply`, `destroy`, `import` and every other `state` command, `replace-provider` included. Give the exact command, also when they ask you to run it.
- **The user** sets the credentials. Name the variables the provider reads; never ask for a value, read one, or write one into a file.
- **Where Terraform runs only in a pipeline**, each step is a pull request of its own, and you read the plan the pipeline posts.

## Steps

1. **Take stock.** `terraform version` must be 1.11 or later. List the `bitbucket_` resources and data sources of every module, each module's `required_providers`, DrFaust92/bitbucket's release in `.terraform.lock.hcl`, and `terraform state list`. A module from a registry or another repository changes there first: say so.
2. **Plan it as it is.** With DrFaust92/bitbucket still in place the plan must show no changes. If it shows any, the user applies or settles them first: they would hide in the migration's plan.
3. **Propose the steps** in one message, and wait for the answer. Say which resources move and under which name, and which stay. Then ask for the two choices the user has not made yet:
   - one module or type at a time (your proposal), or everything at once;
   - for a type that keeps its name, the provider switch at the same address (your proposal), or a `moved` block to a new address, which shows each move in the plan.
4. **Rewrite one step**, as the guides say:
   - Pin DrFaust92/bitbucket at the release in the lock file. Run `terraform init` without `-upgrade`.
   - Each module with a resource that moves names the provider in its own `required_providers`.
   - Follow every reference to what moves: outputs, `depends_on`, `ignore_changes`, `moved` and `import` blocks, and expressions that read `id` or a renamed attribute.
   - A `dynamic` block becomes a `for` expression where the guide turns the block into an attribute.
   - Change nothing else, so the plan shows only the migration.
5. **Plan the step and read every line of it**, as the table below says. Correct the configuration and plan again until each line is accounted for.
6. **Hand it over.** Tell the user which files changed, the plan's counts, each expected update with what it changes in Bitbucket, and the command to apply. A provider switch needs its apply too, though its plan shows no changes: only the apply writes this provider into the state. Atlantis counts such a plan as applied, so ask for the `atlantis apply` comment all the same; HCP Terraform applies it only in a run of the type "Allow empty apply". Once they have applied, plan again: only a plan without changes starts the next step.
7. **Finish** when everything that can move has moved: this provider becomes `bitbucket` and the second name goes, as the migration guide says. What has no counterpart keeps DrFaust92/bitbucket under another name.

## Read the plan

`terraform plan -no-color | grep -E '^  # |^Plan:|^No changes|^Changes to Outputs|^Error'` shows one line per object.

| The plan shows | It means | Do |
|---|---|---|
| `No changes`, or only `has moved to` | the step is right | hand it over |
| an update the migration guide expects | the two providers' defaults or old bugs differ | hand it over, and name the argument that keeps the old value if there is one |
| any other update | the configuration differs from what Bitbucket holds | set the argument to the value left of `->` |
| `must be replaced` | an argument that identifies the object differs; the plan marks it `# forces replacement` | correct that argument |
| `will be created` | no state entry reaches this address | add the `moved` block, or correct its `from` |
| `will be destroyed` | a state entry has no resource | the same |
| an output that changes | its expression read an `id` or a renamed attribute | rewrite it to give the old value |
| an error that names a state entry | this provider cannot convert it, and the state keeps it | leave the resource with DrFaust92/bitbucket and show the user the error |

A line you cannot account for goes to the user, with what you tried. `ignore_changes`, `-target`, `-refresh=false` or a deleted resource block only hides it.
