GOLANGCI_VERSION := 2.12.2

help: ## Show this help.
	@egrep -h '\s##\s' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m  %-30s\033[0m %s\n", $$1, $$2}'

.PHONY: lint
lint: ## Run golangci-lint
	@golangci-lint run

.PHONY: test
test: ## Run every test: the unit tests, and Terraform against the fake or the test workspace (needs terraform)
	@TF_ACC=1 go test -count=1 -race -timeout 20m ./...

.PHONY: cover
cover: ## Run every test and print how much of the provider's code they cover
	@TF_ACC=1 go test -count=1 -race -timeout 20m -coverpkg=./internal/... -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | tail -n 1

.PHONY: docs
docs: ## Write docs/ from the schemas, templates/ and examples/
	@go tool tfplugindocs generate --provider-name bitbucket

.PHONY: install-golangci
install-golangci: ## Install the golangci-lint version CI runs, checked against Go's checksum database
	@go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$(GOLANGCI_VERSION)
