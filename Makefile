.DEFAULT_GOAL := help
VERSION ?= v0.1.0
PKG := github.com/open-ssl/harness_ade_core

.PHONY: help test race cover vet fmt fmt-check lint tidy check example release clean

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-11s\033[0m %s\n", $$1, $$2}'

test: ## Run all tests
	go test ./...

race: ## Run tests with the race detector
	go test -race ./...

cover: ## Tests with a coverage summary (coverage.out)
	go test -coverprofile=coverage.out ./... && go tool cover -func=coverage.out | tail -1

vet: ## go vet
	go vet ./...

fmt: ## Format the code
	gofmt -w .

fmt-check: ## Fail if any file is not gofmt-formatted
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "not formatted:"; echo "$$out"; exit 1; fi

lint: fmt-check vet ## Formatting check + vet

tidy: ## go mod tidy
	go mod tidy

check: lint test ## Everything CI should run

example: ## Validate examples/config.json against the engine
	go test ./engine -run TestExampleConfig -v

release: check ## Tag and push a release: make release VERSION=v0.1.0
	@git diff --quiet && git diff --cached --quiet || (echo "commit your changes first"; exit 1)
	git tag $(VERSION)
	git push origin HEAD $(VERSION)
	@echo "use: go get $(PKG)@$(VERSION)"

clean: ## Remove test artifacts
	rm -f coverage.out
	go clean -testcache
