# terraform-provider-bitbucket

A Terraform provider for [Bitbucket Cloud](https://bitbucket.org), published on the Terraform Registry as `alserda-nl/bitbucket`. It is for Bitbucket Cloud only, not Bitbucket Data Center or Server. It calls Bitbucket through [go-bitbucket-cloud](https://github.com/alserda-nl/go-bitbucket-cloud) and is built on terraform-plugin-framework.

## Usage

```hcl
terraform {
  required_providers {
    bitbucket = {
      source = "alserda-nl/bitbucket"
    }
  }
}

provider "bitbucket" {
  email     = "someone@example.com"
  api_token = var.bitbucket_api_token
}

data "bitbucket_workspace" "acme" {
  workspace = "acme"
}
```

The [provider's documentation](docs/index.md) explains how it logs in and how it reads an object back after a write; each resource and data source has its own page under `docs/`.

## Migrating from DrFaust92/bitbucket

A configuration of the community provider DrFaust92/bitbucket moves to this one without making anything again in Bitbucket: the guide [Migrating from DrFaust92/bitbucket](docs/guides/migrating-from-drfaust92.md) says how. A skill for [Claude Code](https://code.claude.com/docs) follows that guide: it rewrites the configuration a step at a time, runs `terraform plan`, and leaves every apply to you. In Claude Code 2.1.275 or later:

```text
/plugin install bitbucket --marketplace alserda-nl/terraform-provider-bitbucket
/bitbucket:migrate-from-drfaust92
```

## Testing

`make test` runs the unit tests, and Terraform against the fake Bitbucket that go-bitbucket-cloud ships: no credential, no network but for the migration tests' first run (below), and each test has a fake of its own, so the tests run in parallel. `testacc/` holds each resource's and data source's Terraform tests; `internal/provider`'s own tests drive the code every resource shares through `bitbucket_test_object`, a resource only they have. With `BITBUCKET_TEST_WORKSPACE` and a credential in the environment, the tests in `testacc/` run against that workspace instead, and those only the fake can run skip:

```sh
export BITBUCKET_EMAIL=someone@example.com
export BITBUCKET_API_TOKEN=...
BITBUCKET_TEST_WORKSPACE=my-test-workspace make test
```

The credential needs the scopes that each tested resource's and data source's page under `docs/` names, and those of the tests' own calls: `read:project:bitbucket`, `admin:project:bitbucket`, `read:repository:bitbucket`, `admin:repository:bitbucket` and `delete:repository:bitbucket` for the project and repository the variables' tests make once per run, and `read:webhook:bitbucket` and `read:runner:bitbucket` for the check that the workspace is empty. Use a workspace kept for these tests: they refuse to start while it holds a project, and so any repository, a pipeline variable, a webhook or a runner, and fail when it holds one again after them.

The migration tests run the `terraform` binary themselves, from `TF_ACC_TERRAFORM_PATH` or the `PATH`, and need the Terraform Registry on a machine's first run, also against the fake: `terraform init` installs the community provider DrFaust92/bitbucket, which users move from, for a state that names it. They keep each release in the user's cache folder and install it from there later, without the network. Against the test workspace they first make variables with that provider, logged in with the same API token; with `BITBUCKET_DRFAUST92_STATE` set to a folder, they keep there the state it wrote. Against the fake they start from `testacc/testdata`, such state with every name and ID made up.

Bitbucket refuses every group change in a workspace administered at admin.atlassian.com, whose groups are managed in Atlassian Administration instead of the workspace's settings in Bitbucket. A new workspace is such a workspace, so against the test workspace the group tests skip, but for one that expects that refusal. They run against Bitbucket only in the workspace `BITBUCKET_GROUP_TEST_WORKSPACE` names, one whose groups are managed in its settings in Bitbucket:

```sh
BITBUCKET_GROUP_TEST_WORKSPACE=my-group-workspace make test
```

There they make groups whose names start with `tfacc-`, add only the credential's own account to them, and delete them. A test fails when one of its groups is there before it starts or after it ends, so a group a stopped run left behind, or a second run at the same time, fails it. The credential needs the scopes `bitbucket_group`'s page names, and `read:workspace:bitbucket` to find its own account among the workspace's members. The moves of groups first make their group and member with DrFaust92/bitbucket, and check that its state holds what they write themselves for the fake; they keep no copy.

## Development

```sh
make install-golangci  # installs the golangci-lint version CI runs
make lint              # runs whatever golangci-lint is on the PATH
make test              # every test, with the race detector; needs terraform
make cover             # every test, and how much of the code they cover
make docs              # docs/ from the schemas, templates/ and examples/
```

## Versioning

Releases follow [semantic versioning](https://semver.org). A maintainer releases a version by pushing its tag, such as `v0.1.0`; GoReleaser builds and signs it, and the Terraform Registry publishes it. Until v1.0.0, a minor release may break a configuration; the [release notes](https://github.com/alserda-nl/terraform-provider-bitbucket/releases) say where.

## Contributing

Issues and pull requests are welcome. Run `make lint`, `make test` and `make docs` before opening one, and title the pull request as a [Conventional Commit](https://www.conventionalcommits.org): `main` takes squash merges only.

## License

MPL-2.0
