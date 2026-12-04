GO ?= go
GOFLAGS ?= -mod=mod
VERSION ?= $(shell sed -n 's/.*const Version = "\([^"]*\)".*/\1/p' internal/cli/config.go)
GO_SOURCES := $(shell find cmd internal -type f -name '*.go' -not -path '*/vendor/*')

check:
	@unformatted="$$(gofmt -l $(GO_SOURCES))"; test -z "$$unformatted" || { echo "gofmt required:"; echo "$$unformatted"; exit 1; }
	GOFLAGS=$(GOFLAGS) $(GO) vet ./...
	GOFLAGS=$(GOFLAGS) $(GO) test ./...
	GOFLAGS=$(GOFLAGS) $(GO) build ./...

test:
	GOFLAGS=$(GOFLAGS) $(GO) test ./...

build:
	GOFLAGS=$(GOFLAGS) $(GO) build -o target/debug/beehive ./cmd/beehive

web:
	cd web && npm ci && npm run build

web-e2e:
	mkdir -p target/debug
	GOFLAGS=$(GOFLAGS) $(GO) build -o target/debug/beehive ./cmd/beehive
	cd web && npm ci && npx playwright install chromium && BEEHIVE_BIN=$(abspath target/debug/beehive) node e2e/restart.mjs

desktop:
	sh desktop/install.sh

package:
	GOFLAGS=$(GOFLAGS) $(GO) run ./cmd/package-release --version "$(VERSION)" --out-dir target/release-package

PLATFORM = $(shell go env GOOS)-$(if $(filter amd64,$(shell go env GOARCH)),x64,$(shell go env GOARCH))

install-local:
	mkdir -p target/fast-release
	GOFLAGS=$(GOFLAGS) $(GO) build -o target/fast-release/beehive ./cmd/beehive
	GOFLAGS=$(GOFLAGS) $(GO) run ./cmd/package-release --version "$(VERSION)" --binary target/fast-release/beehive --out-dir target/fast-release-package
	sh install-rust.sh --archive target/fast-release-package/beehive-$(VERSION)-$(PLATFORM).tar.gz

deny:
	@command -v govulncheck >/dev/null 2>&1 || { echo "govulncheck not installed (see https://go.dev/doc/tutorial/govulncheck)"; exit 1; }
	GOFLAGS=$(GOFLAGS) govulncheck ./...

audit: deny

actionlint:
	@command -v actionlint >/dev/null 2>&1 || { echo "actionlint not installed (see rhysd/actionlint releases)"; exit 1; }
	actionlint .github/workflows/*.yml

.PHONY: check test build web web-e2e desktop package install-local deny audit actionlint
