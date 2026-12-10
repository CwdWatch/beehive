GO ?= go
GOFLAGS ?= -mod=mod
VERSION ?= $(shell sed -n 's/^var Version = "\([^"]*\)".*/\1/p' internal/cli/config.go)
GO_SOURCES := $(wildcard *.go) $(shell find cmd internal -type f -name '*.go' -not -path '*/vendor/*')

check:
	@unformatted="$$(gofmt -l $(GO_SOURCES))"; test -z "$$unformatted" || { echo "gofmt required:"; echo "$$unformatted"; exit 1; }
	GOFLAGS=$(GOFLAGS) $(GO) vet ./...
	GOFLAGS=$(GOFLAGS) $(GO) test ./...
	GOFLAGS=$(GOFLAGS) $(GO) build ./...

test:
	GOFLAGS=$(GOFLAGS) $(GO) test ./...

race:
	CGO_ENABLED=1 GOFLAGS=$(GOFLAGS) $(GO) test -race -timeout 30m ./...

build:
	GOFLAGS=$(GOFLAGS) $(GO) build -o target/debug/beehive ./cmd/beehive

web:
	cd web && npm ci && npm run build

web-e2e:
	mkdir -p target/debug
	GOFLAGS=$(GOFLAGS) $(GO) build -o target/debug/beehive ./cmd/beehive
	cd web && npm ci && npx playwright install chromium && BEEHIVE_BIN=$(abspath target/debug/beehive) node e2e/restart.mjs
	cd web && BEEHIVE_BIN=$(abspath target/debug/beehive) node e2e/no-session.mjs

desktop:
	sh desktop/install.sh

PACKAGE_OUT ?= target/release-package
PLATFORM = $(shell $(GO) env GOOS)-$(if $(filter amd64,$(shell $(GO) env GOARCH)),x64,$(shell $(GO) env GOARCH))

package:
	mkdir -p "$(PACKAGE_OUT)"
	CGO_ENABLED=0 GOFLAGS=$(GOFLAGS) $(GO) build -trimpath -ldflags "-X github.com/csmoke66/beehive/internal/cli.Version=$(VERSION)" -o "$(PACKAGE_OUT)/beehive" ./cmd/beehive
	python3 -B scripts/package_release.py --version "$(VERSION)" --platform "$(PLATFORM)" --binary "$(PACKAGE_OUT)/beehive" --out-dir "$(PACKAGE_OUT)"

install-local: package
	sh install-rust.sh --archive "$(PACKAGE_OUT)/beehive-$(VERSION)-$(PLATFORM).tar.gz"

deny:
	@command -v govulncheck >/dev/null 2>&1 || { echo "govulncheck not installed (see https://go.dev/doc/tutorial/govulncheck)"; exit 1; }
	GOFLAGS=$(GOFLAGS) govulncheck ./...

audit: deny

actionlint:
	@command -v actionlint >/dev/null 2>&1 || { echo "actionlint not installed (see rhysd/actionlint releases)"; exit 1; }
	actionlint .github/workflows/*.yml

.PHONY: check test race build web web-e2e desktop package install-local deny audit actionlint
