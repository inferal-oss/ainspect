# ainspect — build, test and install.

BINARY  := ainspect
PKG     := github.com/inferal-oss/ainspect
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(PKG)/internal/cli.Version=$(VERSION)
PREFIX  ?= $(HOME)/.local

.PHONY: all build install uninstall test vet fmt check linux screenshot clean help

all: check build ## Check and build (default)

build: ## Build ./bin/ainspect
	go build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BINARY) ./cmd/$(BINARY)

install: build ## Install to $(PREFIX)/bin (default ~/.local/bin)
	install -d $(PREFIX)/bin
	install -m 0755 bin/$(BINARY) $(PREFIX)/bin/$(BINARY)

uninstall: ## Remove $(PREFIX)/bin/ainspect
	rm -f $(PREFIX)/bin/$(BINARY)

test: ## Run the tests
	go test ./...

vet: ## go vet, for this platform and Linux
	go vet ./...
	CGO_ENABLED=0 GOOS=linux go vet ./...

fmt: ## Format the code
	gofmt -w .

check: vet test ## Vet and test
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

linux: ## Cross-compile a Linux amd64 binary (./bin/ainspect-linux-amd64)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BINARY)-linux-amd64 ./cmd/$(BINARY)

screenshot: ## Regenerate the README screenshots from synthetic data
	go run ./tools/screenshot > docs/screenshot.svg
	go run ./tools/screenshot -burn > docs/burn.svg

clean: ## Remove build output
	rm -rf bin

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-z]+:.*## / {printf "  \033[36m%-10s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)
