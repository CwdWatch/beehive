# AGENTS.md

Development rules for Beehive (Go) on csmoke66/beehive, branch `main`.
Every contributor (human or agent) must read this before working on this repo.

## Repository

- **Never set git identity for commits to this repo's history.** Agents must not set
  `user.name`/`user.email` (config or `-c`) or `GIT_AUTHOR_NAME`/`GIT_AUTHOR_EMAIL`/
  `GIT_COMMITTER_NAME`/`GIT_COMMITTER_EMAIL` for commits that land in this repository.
  Those commits carry the identity of the ambient git config. If such a commit fails for a
  missing identity, report it instead of adding config. Allowed: the `*_DATE` variables
  (the golden corpus pins them for reproducibility), throwaway temp repos created by
  tests, and the release automation's bot identity.
- **Never add `Co-authored-by` trailers** — not in commit messages, not in squash
  suggestions, not as attribution for work merged from branches. A PR's commits carry
  one identity: the ambient git config's. Fabricated or hand-written trailers (including
  noreply forms) misattribute commits to unrelated GitHub accounts.
- The repo is csmoke66/beehive; the Go implementation is the product.
- CI runs `.github/workflows/ci.yml` on pushes and PRs, and `release.yml` on version tags
  (releases are published to this repo's GitHub Releases only).

## Style and structure

- Keep each package focused on one owned area, with cycle-free dependencies and a minimal exported API.
- Use gofmt; document exported APIs and new interfaces. Handle errors and avoid opaque positional booleans.
- Aim for files under 2,000 lines including tests. This is advisory; split by responsibility and move related tests and docs with extracted code.
- No single-use helper methods. Name files and packages for their responsibilities.

## Change hygiene

- One logical change per PR. Fixes ride with the change that introduced them when possible; a PR
  that mixes a feature with unrelated lint fixes or refactors hides both from review.
- If dependencies change, update go.mod and go.sum together and explain why existing dependencies cannot host the functionality.
- If a change forces edits across many package internals, fix the boundary instead.
- Do not commit scripts or tools that no workflow, Makefile target, or other code runs (one-off review, parity, or reproduction scripts). Put their results in the PR body as a one-off run with its command and result, not as coverage.
- Do not commit evidence logs, reports, generated outputs, or local venvs and caches that no code or test reads.

## Tests

- Prefer whole-object equality comparisons over field-by-field checks.
- Do not add tests for statically defined values.
- Do not add negative tests for logic that was removed.
- Bug fixes need a regression test that fails without the fix.
- Keep test code in proportion to the change: one discriminating test per behavior change, not several that pin the same behavior or re-check behavior the PR does not change.
- A new test file must be run by something: a runner, glob, loop, or run-time path in `.github/workflows/` or the Makefile. A name missing from those files can still be reached by a glob or a built path, so check those before calling a test unrun.
- Verifiers over self-assessment: tmux user-level tests, golden corpora replayed against real
  captured data. No lane merges without its verifier passing, rerun by the reviewer where
  feasible.
- Tests must wait for observable readiness, not fixed sleeps or retry-to-green loops. If a
  test must be disabled, give a reason at the test. Use isolated ports and temporary paths, and
  restore shared state. Run focused tests when changing their behavior.

## Performance and merge gates

- Nothing user-visible awaits the network. Move network calls off the paint path.
- Run `make check`: it checks gofmt, runs `go vet ./...`, `go test ./...`, and `go build ./...`.
- PRs that change shipped paths need a `.changes/<branch-slug>.md` fragment or the `no-changelog` label.
- State package ownership, dependency direction and any new exported API or dependency in the PR.
- `catalog/models.json` and `catalog/mcp-services.json` are hand-maintained and compiled into the binary. Bulk data files are exempt from size guidance.

## Naming

The product is Beehive; the repo is csmoke66/beehive. Use Beehive naming everywhere
(binary `beehive`, `BEEHIVE_*` environment variables, `~/.beehive`).

Persisted data written by older builds stays readable: a few old spellings are accepted as
read-only aliases (package manifest key `pi`, MCP catalog source/readiness
`prime`/`prime-restricted`). Keep those aliases read-only; always write the Beehive spelling.

## Surface contract (must not change)

- Tools exposed to the model: `bash`, `edit`, `python_repl` (internal helpers: `rename`, `stdout`).
- RLM kernel API in the persistent Python REPL: `rlm.spawn/find_models/collect/list_subagents/delete_subagent/create_session/progress_note`, `rlm.harness` CRUD, `agent_message.send`, `agent_observe`, `compact`, `goal`, `refine`, `attach_image`, skills (markdown + Python) per the skill contract in the base system prompt.
- System prompt structure: layered — cache-stable static layer files (core harness description with the full API surface, mandatory usage rules, opinionated guidelines, per-model additions from the model-prompts TOML rule map) followed by one dynamic tail (packages, project context, skills inventory, MCP servers, environment, session role); the harness digest stays a separate `[harness-digest]` user message. `beehive prompt` dumps the assembled prompt with its layer breakdown.
- CLI shape: `beehive` keeps its existing commands and flags; headless modes (RPC/daemon/session-worker) keep their behavior.

## Packages

- `internal/types`: shared wire and domain types.
- `internal/agent`: provider-independent agent loop.
- `internal/ai`, `internal/models`: providers, streaming and model catalog.
- `internal/core`: session engine, tools, skills, kernel and settings.
- `internal/daemon`: supervisor, workers and wire protocol.
- `internal/web`: web server and embedded frontend.
- `internal/cli` and `cmd/beehive`: command interface and composition.

Keep imports cycle-free and dependencies directed toward lower-level packages. Shared wire and domain vocabulary belongs in `internal/types`. Keep exported surfaces minimal.

## Reliability model

- The daemon is a supervisor: it spawns one worker process per active session instead of hosting sessions in-process. Workers are supervised, restarted with backoff, and sessions persist on disk (append-only JSONL, same layout as `~/.beehive/sessions`) so reattach works even if the supervisor restarts.
- No stubs, no `todo!()`, no swallowed errors (return errors to the caller).

## References

- Cursor Bugbot's PR review rules (`.cursor/BUGBOT.md`) mirror the standards in this file - update both whenever either changes.
