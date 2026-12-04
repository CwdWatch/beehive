# Beehive Go port — plan and conventions

Branch `go`, worktree `/mnt/external/b/code/projects/beehive` (same repository as
`/mnt/external/b/code/projects/prime-agent`). The Go binary must be a drop-in replacement for
the Rust `beehive` binary: same CLI, same files under `~/.beehive`, same wire protocols, same
web UI, same Python kernel runtime (`beehive-runtime/`, unchanged). The Rust sources under
`crates/` stay in this tree as the reference until the switch, then they are deleted.

Not ported: `bh-tui` (the TUI is removed; plain `beehive` in a terminal opens the web UI),
`bh-perf` (dev tooling). The web frontend (`web/`), desktop app (`desktop/`), Python runtime,
skills and scripts stay as they are.

## Layout

Module `github.com/csmoke66/beehive` (go.mod at the repo root, Go 1.27).

| Rust crate | Go package |
| --- | --- |
| bh-types | `internal/types` |
| bh-telemetry | `internal/telemetry` |
| bh-agent | `internal/agent` |
| bh-ai (incl. providers) | `internal/ai` |
| bh-models | `internal/models` |
| bh-core | `internal/core` |
| bh-daemon | `internal/daemon` |
| bh-web | `internal/web` |
| bh-cli | `internal/cli` + `cmd/beehive/main.go` |

One Go package per crate (Rust modules inside a crate reference each other freely; Go
sub-packages would create import cycles). The dependency direction is the crate table in
AGENTS.md; no new edges.

File names: the Rust path under `src/` with `/` replaced by `_`:
`crates/bh-core/src/session_engine/goal_driver.rs` -> `internal/core/session_engine_goal_driver.go`.
A Rust `mod.rs` becomes `<dir>.go`. Tests sit beside the file as `_test.go`.

## Naming

- Keep the Rust type/function name in Go casing (`GoalDriver`, `next_continuation_message` ->
  `NextContinuationMessage`). Exported only when another crate uses it (Rust `pub` used across
  crates); `pub(crate)`/private -> unexported.
- Collision inside one package: prefix the later name with its Rust module in CamelCase
  (`session::Entry` -> `SessionEntry`). `go build` reports the collision as "redeclared".
- `internal/types` is used by everyone. Its owner publishes `docs/go-port/types-map.md` (every
  renamed item and the JSON helpers) early; everyone else codes against the plain Rust names
  and fixes mismatches later.

## Compatibility (the hard requirement)

- JSON must be byte-compatible with the Rust serde output and accept what Rust accepts:
  `rename_all`, `rename`, `alias`, `tag`/`content`, `untagged`, `skip_serializing_if`,
  `default`, `flatten` and the `rest: Map` catch-all that preserves unknown fields
  (custom `MarshalJSON`/`UnmarshalJSON` where needed). Key order of `serde_json` objects is
  preserved (`preserve_order`): use the ordered JSON helper from `internal/types`, never a Go
  map, for objects that are written back.
- Persisted formats: session JSONL, settings, harness state, scheduled jobs, worker records,
  recovery journals, auth store, inbox, kernel state manifests — read and write the same bytes.
- Protocols: the daemon wire protocol (all versions the Rust code accepts), the kernel protocol
  spoken with `beehive-runtime` (Python), the web server HTTP/WebSocket API used by `web/`,
  ACP, RPC, MCP, provider HTTP APIs.
- Same environment variables (`BEEHIVE_*`), paths, file permissions, exit codes and CLI
  flags/subcommands (minus the TUI).

## Go style

- Errors: `fmt.Errorf("...: %w", err)`; no swallowed errors, no panics for control flow.
- Concurrency: goroutines + `context.Context`; `sync.Mutex`; channels. tokio `Notify` -> a
  channel; `watch` -> a small mutex+cond or channel helper in the owning package.
- Logging: `log/slog` (stderr lines that Rust printed with `eprintln!` stay the same text).
- Dependencies: stdlib first. Pre-approved: `github.com/coder/websocket`,
  `gopkg.in/yaml.v3`, `github.com/pelletier/go-toml/v2`, `github.com/google/uuid`,
  `golang.org/x/{sys,crypto,net,term}`. Anything else: add it, and name it in your report.
- `gofmt` every file. `go vet` clean for your files at the end.
- Tests: port the tests that pin wire/disk formats and the important state machines (goal
  driver, queues, compaction, window store, protocol framing). Do not port 1:1; one test per
  behavior; skip TUI tests.

## Shared-tree rules for porters

- Ownership: `docs/go-port/owners/<name>.txt` lists your Rust files; you write only their Go
  counterparts (plus their `_test.go`). Never edit, format, revert, stash or commit another
  owner's files. Never `git add -A`, `git commit -a`, `git stash`, `git reset`, `git checkout --`.
- Commit only your paths: `git add <files> && git commit -m "go(<owner>): ..." -- <files>`;
  if `index.lock` exists, wait a second and retry. Never push. Never set a git identity.
- The repo root has a Rust `vendor/` dir, so plain `go build` fails with a vendor mismatch: always run go commands with `GOFLAGS=-mod=mod`.
- Build check (one build at a time on this machine):
  `GOFLAGS=-mod=mod flock /dev/shm/beehive-go-build.lock nice go build -gcflags=-e ./internal/<pkg>/ 2>&1 | grep -F '<one of your file names>'`
  Other owners' files in the same package may be unfinished; fix errors in your files only.
  A missing symbol that belongs to another owner: code against the expected name and list it
  in your report.
- Safety: never run anything against the user's live daemon (`/tmp/beehive-1000/daemon.sock`),
  never install, never touch `~/.beehive`, `~/.local/share/beehive`, systemd units, or other
  people's processes. Runtime checks only in a throwaway env:
  `T=$(mktemp -d -p /dev/shm); env -i HOME=$T PATH=/usr/bin:/bin TMPDIR=$T BEEHIVE_CODING_AGENT_DIR=$T/agent DO_NOT_TRACK=1 <binary> ...`
  and delete `$T` afterwards. Use `/dev/shm` for scratch, never `/var/tmp`.
