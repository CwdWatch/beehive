# Merge gate (AGENTS.md): fmt + clippy + test + release build must pass before every merge.
check:
	cargo fmt --all --check
	cargo clippy --workspace --exclude bh-tui --all-targets -- -D warnings
	$(MAKE) test
	cargo build --release --workspace

# The TUI is deprecated: bh-tui and the bh-cli end-to-end binaries that drive
# it (every bh-cli test target that links bh-tui or opens a pty) are skipped
# here, since they are ~40% of the workspace test wall time (real-time pty
# waits). They stay runnable through `make test-tui`. CI skips them too.
CLI_ALL_TESTS = $(sort $(patsubst crates/bh-cli/tests/%.rs,%,$(wildcard crates/bh-cli/tests/*.rs)) $(patsubst crates/bh-cli/tests/%/main.rs,%,$(wildcard crates/bh-cli/tests/*/main.rs)))
CLI_TUI_TESTS = $(foreach t,$(CLI_ALL_TESTS),$(if $(shell grep -l 'bh_tui\|openpty' crates/bh-cli/tests/$(t).rs crates/bh-cli/tests/$(t)/*.rs 2>/dev/null),$(t)))
CLI_TESTS = $(filter-out $(CLI_TUI_TESTS),$(CLI_ALL_TESTS))

# cargo-nextest runs every test in its own process and all test binaries in
# parallel (cargo test runs binaries one at a time); fall back to cargo test
# when it is not installed (cargo install cargo-nextest --locked).
CLI_TUI_FILTER = $(subst $(space),|,$(foreach t,$(CLI_TUI_TESTS),binary(=$(t))))
space := $(subst ,, )
# These binaries wait for every `python -m rlm.repl` on the machine to appear
# or disappear, so kernels of concurrently running tests break them: run them
# alone, after the parallel pass.
MACHINE_WIDE_KERNEL_FILTER = binary(=kernel_dispose_e2e) | binary(=persistent_shells_e2e) | binary(=replacement_kernel_e2e)

PARALLEL_FILTER = not (package(bh-cli) and ($(CLI_TUI_FILTER))) and not ($(MACHINE_WIDE_KERNEL_FILTER))

# CI: build once (test-archive), then run hash partitions of the archive in
# parallel jobs (test-partition ARCHIVE=... PART=k/N). The machine-wide
# binaries run serially in one job through `test-machine-wide`.
# Extract over the workspace root: test binaries embed absolute CARGO_BIN_EXE_* paths into target/.
EXTRACT ?= .

test-archive:
	cargo nextest archive --workspace --exclude bh-tui --locked --archive-file $(ARCHIVE)

test-partition:
	cargo nextest run --archive-file $(ARCHIVE) --extract-to $(EXTRACT) --extract-overwrite --workspace-remap . --no-fail-fast --partition hash:$(PART) -E '$(PARALLEL_FILTER)'

test-machine-wide:
	cargo nextest run --archive-file $(ARCHIVE) --extract-to $(EXTRACT) --extract-overwrite --workspace-remap . --no-fail-fast --test-threads 1 -E '$(MACHINE_WIDE_KERNEL_FILTER)'

test:
ifneq ($(shell cargo nextest --version 2>/dev/null),)
	cargo nextest run --workspace --exclude bh-tui --no-fail-fast -E '$(PARALLEL_FILTER)'
	cargo nextest run -p bh-daemon --no-fail-fast --test-threads 1 -E '$(MACHINE_WIDE_KERNEL_FILTER)'
else
	cargo test --workspace --exclude bh-tui --exclude bh-cli
	cargo test -p bh-cli --bins $(addprefix --test ,$(CLI_TESTS))
endif
	python3 scripts/release/test_install_seed.py

test-tui:
	cargo test -p bh-tui
	cargo test -p bh-cli $(addprefix --test ,$(CLI_TUI_TESTS))


# Supply-chain gates — local mirrors of the
# ci.yml workflow jobs. They fail loudly when the tool is missing instead of
# silently skipping the gate.

# Frontend bundle: type-check, build, and refresh the committed assets embedded by bh-web.
web:
	cd web && npm ci && npm run build

# Browser end-to-end check of the web UI against a throwaway daemon (not part of `make test`).
web-e2e:
	cargo build -p bh-cli
	cd web && npm ci && npx playwright install chromium && BEEHIVE_BIN=$(abspath $(or $(CARGO_TARGET_DIR),target)/debug/beehive) node e2e/restart.mjs

# Desktop window for the daemon's web UI (Electron), installed for the current user.
desktop:
	sh desktop/install.sh

deny:
	@command -v cargo-deny >/dev/null 2>&1 || { echo "cargo-deny not installed (cargo install cargo-deny --locked)"; exit 1; }
	cargo deny --all-features --workspace check advisories licenses

# Lints every workflow file (.github/workflows/ is the one home for
# workflow files).
actionlint:
	@command -v actionlint >/dev/null 2>&1 || { echo "actionlint not installed (see rhysd/actionlint releases)"; exit 1; }
	actionlint .github/workflows/*.yml

# GLIBC baseline gate (the release.yml build-gnu jobs): a
# GNU/Linux artifact must not require symbols above GLIBC_2.35, the Ubuntu
# 22.04 release baseline. No-op on non-GNU hosts; the authoritative gate runs
# in CI inside the ubuntu:22.04 build container. POSIX sh throughout: make
# runs recipes with /bin/sh, which is dash on Ubuntu (no [[ ]], no ==).
glibc-gate:
	@case "$(TARGET)" in *-linux-gnu) \
		if ! objdump -T "$(GLIBC_BINARY)" >/dev/null 2>&1; then \
			echo "glibc-gate: unable to inspect $(GLIBC_BINARY) with objdump (build and split first)" >&2; exit 1; \
		fi; \
		syms="$$(objdump -T "$(GLIBC_BINARY)" | grep -o 'GLIBC_[0-9.]*' || true)"; \
		if [ -z "$$syms" ]; then \
			echo "glibc-gate: no GLIBC symbols found in $(GLIBC_BINARY) - refusing to pass without evidence" >&2; exit 1; \
		fi; \
		max_glibc="$$(printf '%s\n' "$$syms" | sort -Vu | tail -1)"; \
		echo "highest GLIBC symbol required: $${max_glibc}"; \
		top="$$(printf '%s\nGLIBC_2.35\n' "$$max_glibc" | sort -Vu | tail -1)"; \
		if [ "$$top" != "GLIBC_2.35" ]; then \
			echo "binary requires $${max_glibc}, above the GLIBC_2.35 (Ubuntu 22.04) baseline" >&2; exit 1; \
		fi \
		;; esac

# Local mirror of the release build-job gates:
# release build against the committed lockfile, deterministic tarball assembly,
# then end-to-end verification of the host-target artifact. The vendored
# beehive-runtime/ at the repo root is the default runtime sidecar
# (kernel-packaging lane); pass RUNTIME_DIR to re-anchor it.
VERSION := $(shell sed -n 's/^version *= *"\([^"]*\)".*/\1/p' Cargo.toml | head -1)
TARGET := $(shell rustc -vV | sed -n 's/^host: //p')
RUNTIME_DIR ?=
RUNTIME_FLAG = $(if $(RUNTIME_DIR),--runtime-dir $(RUNTIME_DIR),)

# Bundled catalog assets: generated at build time from the offline fixture
# snapshot (it passes the full packer gates), never committed.
CATALOG_ASSETS_DIR = target/catalog-assets
CATALOG_ASSETS_FLAG = --catalog-assets $(CATALOG_ASSETS_DIR)

# Mirror the Linux CI split: Cargo's executable remains unstripped and the
# archive receives a separate shipped ELF plus its detached decoder.
ifneq ($(filter %-unknown-linux-gnu,$(TARGET)),)
RELEASE_BINARY = target/release/dist/beehive
RELEASE_DECODER = target/release/dist/beehive-$(VERSION)-$(if $(filter aarch64-%,$(TARGET)),linux-arm64,linux-x64).debug.gz
RELEASE_ASSEMBLE_FLAGS = --binary $(RELEASE_BINARY) --decoder $(RELEASE_DECODER)
RELEASE_SPLIT = python3 scripts/release/split_debug.py --binary target/release/beehive --shipped $(RELEASE_BINARY) --out target/release/dist --version "$(VERSION)" --target "$(TARGET)"
RELEASE_VERIFY_DECODER = python3 scripts/release/verify_decoders.py target/release/dist
RELEASE_PACKAGE_BUILD = cargo build --release --locked -p bh-cli --bin beehive
RELEASE_PACKAGE_FLAGS = --binary $(RELEASE_BINARY) --decoder $(RELEASE_DECODER) --skip-build
GLIBC_BINARY = $(RELEASE_BINARY)
else
RELEASE_ASSEMBLE_FLAGS =
RELEASE_SPLIT = :
RELEASE_VERIFY_DECODER = :
RELEASE_PACKAGE_BUILD = :
RELEASE_PACKAGE_FLAGS =
endif

catalog-assets-fixture:
	python3 scripts/release/bundle_catalog.py generate --fixture --out $(CATALOG_ASSETS_DIR)

release-dry-run:
	cargo build --release --locked --workspace
	$(RELEASE_SPLIT)
	$(MAKE) glibc-gate
	python3 scripts/release/bundle_catalog.py generate --fixture --out $(CATALOG_ASSETS_DIR)
	python3 scripts/release/assemble_artifacts.py \
		--repo-root . --version "$(VERSION)" --target "$(TARGET)" $(RUNTIME_FLAG) \
		$(RELEASE_ASSEMBLE_FLAGS) $(CATALOG_ASSETS_FLAG) --out-dir target/release/dist
	$(RELEASE_VERIFY_DECODER)
	python3 scripts/release/verify_release.py \
		--dist-dir target/release/dist --version "$(VERSION)" --target "$(TARGET)"

# Optional hardening: embed the dependency list in the binary for incident
# response.
audit-build:
	@command -v cargo-auditable >/dev/null 2>&1 || { echo "cargo-auditable not installed (cargo install cargo-auditable --locked)"; exit 1; }
	cargo auditable build --release --locked --workspace

# Packaging dry-run: stage the exe-adjacent release layout, version-pin,
# hash, and tar the artifact under target/release-package. Generates the
# bundled catalog assets first.
package:
	$(RELEASE_PACKAGE_BUILD)
	$(RELEASE_SPLIT)
	python3 scripts/release/bundle_catalog.py generate --fixture --out $(CATALOG_ASSETS_DIR)
	python3 scripts/package_release.py $(RELEASE_PACKAGE_FLAGS) $(CATALOG_ASSETS_FLAG)

# Local install from a fast build: the same package + install-rust.sh --archive
# path as `make package`, but built with the `fast-release` profile (no LTO,
# 16 codegen units, incremental), so a one-file change relinks in seconds
# instead of minutes. Output goes to target/fast-release-package; never use it
# for a published artifact. Linux/GNU only (it reuses the release split step).
FAST_DIST = target/fast-release/dist
FAST_PLATFORM = $(if $(filter aarch64-%,$(TARGET)),linux-arm64,linux-x64)
install-local:
	cargo build --profile fast-release --locked -p bh-cli --bin beehive
	python3 scripts/release/split_debug.py --binary target/fast-release/beehive --shipped $(FAST_DIST)/beehive --out $(FAST_DIST) --version "$(VERSION)" --target "$(TARGET)"
	python3 scripts/release/bundle_catalog.py generate --fixture --out $(CATALOG_ASSETS_DIR)
	python3 scripts/package_release.py --binary $(FAST_DIST)/beehive --decoder $(FAST_DIST)/beehive-$(VERSION)-$(FAST_PLATFORM).debug.gz --skip-build --out-dir target/fast-release-package $(CATALOG_ASSETS_FLAG)
	sh install-rust.sh --archive target/fast-release-package/beehive-$(VERSION)-$(FAST_PLATFORM).tar.gz

# Bundled-catalog gates (scripts/release/test_catalog_assets.py): the
# offline fixture passes the full packer validation, the packer hard-fails
# on missing/invalid assets, and the assets land in the tarball layout the installer expects.
catalog-assets-gates:
	python3 scripts/release/test_catalog_assets.py

# Same-out-dir multi-target decoder metadata and promotion identity.
decoder-manifest-gates:
	python3 scripts/release/test_decoder_manifest.py

# Local one-command perf run (crates/bh-perf/README.md documents the
# scenario set): build the release binaries, generate the small corpus,
# bench every scenario 10x, print the table. Run it on a quiet machine —
# the numbers are wall-clock latencies of the interactive surfaces.
perf:
	cargo build --release --locked -p bh-cli --bin beehive -p bh-perf --bin bh-perf
	./target/release/bh-perf run --binary target/release/beehive \
		--profile small --out target/perf --runs 10
	./target/release/bh-perf report --baseline crates/bh-perf/baseline.json \
		--results target/perf/results/*.json


# The changelog fold's contract battery (RELEASE-FLOW-PROPOSAL.md §8): the
# fold is the release-PR's changelog half, and the pathspec security case is
# first - a fragment NAME is data, never a git pathspec, so no root-level
# markdown file can ever become a fold deletion candidate.
fold-gates:
	python3 scripts/release/test_fold_changelog.py

# Real-binary lifecycle checks: each script starts its own isolated daemon.
# Needs target/debug/beehive and the kernel venv (`beehive --beehive-bootstrap`).
LIFECYCLE_RECEIPTS ?= $(or $(RUNNER_TEMP),/tmp)/receipts
lifecycle-checks:
	@status=0; \
	export PA_RUST_BINARY="$(CURDIR)/target/debug/beehive"; \
	export BEEHIVE_KERNEL_PYTHON="$$HOME/.beehive/kernel-venv/bin/python"; \
	export PA_E2E_KERNEL_PYTHON="$$BEEHIVE_KERNEL_PYTHON"; \
	python3 scripts/test_lifecycle_lib.py || status=1; \
	for check in scripts/check_*.py; do \
	  name=$$(basename "$${check%.py}"); \
	  test="scripts/test_$$name.py"; \
	  if [ -f "$$test" ]; then python3 "$$test" || status=1; fi; \
	  python3 "$$check" --receipt "$(LIFECYCLE_RECEIPTS)/$$name.json" || status=1; \
	done; \
	exit $$status

.PHONY: lifecycle-checks check web web-e2e desktop deny actionlint glibc-gate release-dry-run audit-build package catalog-assets-fixture catalog-assets-gates decoder-manifest-gates fold-gates perf test-archive test-partition test-machine-wide
