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

## Testing

`make test` runs the unit tests, and Terraform against the fake Bitbucket that go-bitbucket-cloud ships: no credential and no network, and each test has a fake of its own, so the tests run in parallel. `testacc/` holds each resource's and data source's Terraform tests; `internal/provider`'s own tests drive the code every resource shares through `bitbucket_test_object`, a resource only they have. With `BITBUCKET_TEST_WORKSPACE` and a credential in the environment, the tests in `testacc/` run against that workspace instead, and those only the fake can run skip:

```sh
export BITBUCKET_EMAIL=someone@example.com
export BITBUCKET_API_TOKEN=...
BITBUCKET_TEST_WORKSPACE=my-test-workspace make test
```

The credential needs the scopes that each tested resource's and data source's page under `docs/` names, and `read:project:bitbucket` for the check that the workspace holds no project. Use a workspace kept for these tests: they refuse to start while it holds a project, and so any repository, and fail when it holds one again after them.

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
