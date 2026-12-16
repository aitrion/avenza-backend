VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
TEST_MONGO_URI ?= mongodb://localhost:27017/?directConnection=true

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

.PHONY: run
run: ## Run the API locally (reads .env)
	go run ./cmd/api

.PHONY: build
build: ## Build the API binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o bin/avenza-api ./cmd/api

.PHONY: test
test: ## Run unit tests with the race detector
	go test -race -count=1 ./...

.PHONY: test-integration
test-integration: ## Run integration tests against local Docker MongoDB
	docker compose up -d --wait mongo
	TEST_MONGO_URI="$(TEST_MONGO_URI)" go test -race -count=1 -tags=integration ./tests/...

.PHONY: cover
cover: ## Run unit tests with a coverage report
	go test -race -count=1 -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

.PHONY: fmt
fmt: ## Format code
	gofmt -s -w .

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run ./...

.PHONY: check
check: vet lint test ## Run everything CI runs

.PHONY: tidy
tidy: ## Tidy go.mod/go.sum
	go mod tidy

.PHONY: docker-up
docker-up: ## Start local MongoDB
	docker compose up -d --wait mongo

.PHONY: docker-up-all
docker-up-all: ## Start MongoDB and the API container
	docker compose --profile api up -d --build --wait

.PHONY: docker-down
docker-down: ## Stop the local stack (data volume is kept)
	docker compose --profile api down

.PHONY: docker-build
docker-build: ## Build the production image
	docker build --build-arg VERSION=$(VERSION) -t avenza-api:$(VERSION) .
