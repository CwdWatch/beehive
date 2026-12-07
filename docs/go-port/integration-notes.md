# Go-port integration notes

## Current integration

- The daemon initializes its child host with the global child model allowlist, separate from the root session's unrestricted model selection. Core assembly wires child semantic edges, and the daemon supplies child usage attribution and inbox delivery.
- The worker captures the durable prompt leaf before admitting a prompt to a file-backed session. `TestWorkerCapturesPromptContextBoundaryOnlyForFileBackedStore` covers that ordering and the in-memory exception.
- The worker counts background-wake pauses in session telemetry. RPC dispatches session commands and refinement, passes prompt cancellation into core admission, and uses the core HTML exporter.
- The production prompt loop uses `RunTurnWithAutoRetry` and provider failover from `AgentSessionEngine.RunPrompt`. `RunTurnLoop`, `RunModelTurn`, and `RunTurnOnce` remain separate helpers without a production caller. Compare actual behavior before wiring them in; a second admission path could duplicate transcript rows.

## Go-only source rehearsal

A tracked-source export of `43be0a8d4` built and ran without `.cargo`, `Cargo.toml`,
`Cargo.lock`, `crates/`, `deny.toml`, or `vendor/` after moving these files byte for byte:

| From | To |
| --- | --- |
| `crates/bh-models/catalog/{models,mcp-services}.json` | `catalog/` |
| `crates/bh-core/src/prompts/layers/model_prompts.json` | `catalog/model_prompts.json` |
| `crates/bh-types/tests/data/captured-shapes.jsonl` | `internal/types/testdata/captured-shapes.jsonl` |
| `crates/bh-core/tests/fixtures/mcp/plugins-catalog.v2.json` | `internal/core/testdata/mcp/plugins-catalog.v2.json` |
| `crates/bh-core/tests/golden/corpus/{ipython,schema}.json` | `internal/core/testdata/golden/` |

The rehearsal retargeted `catalog_embed.go`, the Go archive catalog staging
in `scripts/package_release.py`, and the three Go fixture consumers. The MCP
schema test used the embedded catalog; the golden replay used package-relative
fixture paths. With a scrubbed environment and short temp paths, `go build ./...`,
`go test ./... -count=1`, `go vet ./...`, and `make package` passed. Both the
worker and Python verifiers passed against the extracted Linux x64 archive.

The seven moves are now applied in the shared checkout. The retained Rust
build and tests reference the same files as Go. The rehearsal did not exercise
the legacy Rust source archive or its Homebrew formula, or establish native
ARM64 or macOS execution. At cutover, review the legacy packager mode, source
assembly, and dependency notices separately.

## Cutover checklist

| Gate | Evidence | Before switching |
| --- | --- | --- |
| Linux x86-64 package | At `c38b2569e`, the checksum-verified Rust-free source archive passed vet, tests, and build. The package built from it passed checksum, version, bundled skills, worker startup and cleanup, and Python execution. Browser-owned `--no-session` and direct and alternate saved-session continuation passed at `9c2281026`. At `d9c92f08b`, the Chromium restart test timed out once, then passed both a diagnostic run and an unmodified rerun. | Require the package and browser checks on the eventual release candidate. |
| Linux ARM64 and macOS | Cross-builds passed. Native checks are configured for Linux ARM64 and both macOS architectures, but no hosted results have been verified. | Run the configured checks on matching CI runners. Local Linux x86-64 results do not cover these targets. |
| Saved data and protocols | Focused Rust/Go comparisons covered saved-session replay and restart, compaction, billing, and ACP. At `4ef1ec1bb`, the full Go suite, vet, and focused race tests passed on Linux x86-64. | Treat the comparisons as evidence for the exercised cases, not for every provider or wire variant. |
| Rust source removal | The seven assets moved. CI now builds, tests, and packages the output of the source assembler without `crates/`, Cargo inputs, or `vendor/`. The unpublished Homebrew candidate now builds with Go; the current release workflow does not publish that source archive. | Keep the Rust reference through cutover. Decide whether the Homebrew source candidate is part of the release before wiring publication. |

Local verification does not authorize a push, release, or removal of the Rust reference.

## Suspected Rust bugs

- `crates/bh-daemon/src/revival_gate.rs::revival_veto` returns no veto when `busy_recorded_at` is absent, despite the comment saying missing evidence cannot prove freshness. Rust journal records with no `recordedAt` are skipped, so the boot can still revive without busy evidence; the Go port preserves that behavior. Verify the intended policy before changing Rust and Go together.
- `crates/bh-daemon/src/session_input_pause.rs::InputPauseTable::release` maps both wrong-client and wrong-session releases to `OwnedByAnotherClient`. The Go port now matches that wire outcome; verify whether the generic error is intentional before changing Rust diagnostics.
