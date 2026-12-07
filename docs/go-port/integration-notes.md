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

## Recent local verification

On Linux x86-64 at `1a8fcc90d`, a packaged rehearsal generated the fixture
catalog (`bundle_catalog.py generate --fixture`), assembled the version `1.2.3`
source archive, and verified source and binary archive checksums. The extracted
source had no `Cargo.toml`, `crates/`, or `vendor/`; `make package VERSION=1.2.3`
passed. The extracted binary reported its version and bundled skills; the packaged
worker and Python kernel verifiers passed. Both `web/e2e/restart.mjs` and
`web/e2e/no-session.mjs` passed with an offline npm cache and headless Chromium,
including direct and alternate saved-session continuation and browser-owned worker
cleanup. This was a local rehearsal, not a published release or hosted native run.

A later Rust-free Linux x86-64 package built from `197342182` passed the
packaged worker and Python checks. All 12 bundled dependency notice files matched
their source files. This is recorded local evidence, not a native hosted run.

At `8806ca6fc21cf6074fdf10cecd38f1880489b472`, a local Linux x86-64
version `1.2.3` rehearsal used Go 1.27.4 and uv 0.12.23. A fixture catalog
and checksum-verified source archive contained none of `.cargo`, `Cargo.toml`,
`Cargo.lock`, `crates/`, `deny.toml`, or `vendor/`. The extracted source built
a checksum-verified package with `GOPROXY=off`, `GOFLAGS=-mod=mod`, and
`GOTOOLCHAIN=local`. The packaged worker verifier and Python kernel verifier
passed; the latter used `--offline` with a private copied uv cache and CPython
3.11.16, not a user environment. Source archive SHA-256:
`65c2a625c07a3d7d10dd13b859bcae28de1c59625464d6ff12eb8d752007531b`;
binary archive SHA-256:
`688735d12d2ddae2191cf27f9bfea64aa317aad98c9a978e6fb1b719ce693364`.
This run did not verify first-time network bootstrap, source vet or full tests,
Chromium, or hosted native targets. Native gates remain separate, and this
historical result does not establish the state of current HEAD.

At `f096d0b316e1b48f98956a2da2e4d06ca5f7155a`, a local Rust-free
package rehearsal verified the source and binary archive checksums and passed the
packaged worker verifier. It did not run the Python verifier; the offline Python
evidence remains the earlier `8806ca6fc` rehearsal above. This is local evidence,
not a hosted result or a claim of broader compatibility.

At clean `913cb142b`, `go test ./... -count=1 -timeout=4m`, `go vet ./...`,
and focused race tests in `ai`, `core`, `web`, and `daemon` passed on Linux
x86-64. At `83115d80e`, the full Go suite, vet, and focused races passed using
a private copied CPython runtime. First-time runtime bootstrap was not verified.
Neither integrated run establishes byte parity for the formats and protocols below.

At `21609110b`, a pinned Git tree built a Linux x86-64 package locally with
`make package VERSION=1.2.3 PLATFORM=linux-x64` and cached Go dependencies.
The archive checksum
`7d42272f58b41fc5d01be16a68908cbc5cbf9dfc0f8b4d22d36c072e73e5bc75`
verified. The extracted binary reported `1.2.3`, and the packaged worker verifier
passed against a throwaway daemon. All 54 release fixture tests passed on this
snapshot. This package run did not test the Rust-free source assembler, the
browser, Python bootstrap, or hosted native runners.

At `e01b74951`, the source assembler exported a pinned tree with fixture
catalogs. The source archive SHA-256 was
`7313573dbb3fe5b8fa6941b3f61d4a36742f9fdcd1176ad71b4219e27d8dbabe`.
The extracted tree contained none of `.cargo`, `Cargo.lock`, `Cargo.toml`,
`crates`, `deny.toml`, or the root `vendor` directory. Vet and the full Go
suite passed with a private copied Python runtime and a short `TMPDIR` for
Unix socket tests. The Linux x86-64 package built from that tree verified as
`04bdeefa8f4e975fc3be94a2fe5b6b24419455ac95dc9cc4d4af7ce33a86d700`;
the extracted binary reported `1.2.3` and passed the worker verifier. This
run did not cover the packaged Python verifier, first-time bootstrap, browser
checks, or hosted native targets.

At `311910073`, the checksum-verified Linux x86-64 package
(`06685fd883c3256d61695fbf232b7990c31a5a00096a1261b7f38387e4d740b0`) passed both
packaged Chromium scripts: daemon restart and session recovery, browser-owned
no-session cleanup, and direct and alternate saved-session continuation. This
was a local test using cached Chromium and a throwaway daemon, not a hosted
native run or a packaged Python bootstrap check.

At `a7b91af5d`, the Linux x86-64 package SHA-256 was
`477d0dadb671d6d2f668f2f04be95865625ce57bab7d75abce888095dab8572f`. The extracted worker and both Chromium scripts passed, including
restart recovery, no-session cleanup, and direct and alternate continuation.
Browser setup initially hit a scratch filesystem quota; moving its dependencies
to disk let both scripts pass against the same extracted package. The Go suite,
vet and focused race tests passed on this commit. Packaged Python and native
hosted targets were not exercised.

At `c007ad580`, the pinned Linux x86-64 package checksum verified
(`19f71f9f251016b2b786925590f8d79987edd8211b622ad78db55c8ff37f9086`).
The packaged Python verifier used a private copied CPython 3.11.16 and a
bounded offline uv cache. The bootstrap located Python but stopped at
`uv venv --managed-python --seed` because it could not resolve `pip` from
that cache. The provenance probe did not run. All 58 release tests passed,
including the mock provenance cases; those are not packaged runtime evidence.

At `243afbdd7`, a pinned Rust-free source archive with fixture catalogs
verified as `d788f2284cf62a177f7cac11b50880c251ad6eafd196773db225e194132c5d3f`. The extracted tree contained no Rust build inputs,
its bundled Python REPL matched the pinned tree byte-for-byte, and `go vet
./...` and `go build -trimpath ./...` passed. This did not run Python bootstrap
or produce native release evidence.

At `84d75fe4d`, the Linux x86-64 package checksum verified
(`ee123dca3d546a9ca7ebdae8e247b3b85884e69cd946c39858e4f7ca31bdd770`), and the extracted packaged Python provenance verifier passed
with a private copy of CPython 3.11.16 and a bounded offline cache. Restricting
`PATH` to `/usr/bin:/bin` selected uv 0.13.12, whose cache namespaces match
the copied cache. The earlier failing run selected uv 0.12.23, which could
not see those cache entries. This was a seeded offline run, not an empty-cache
bootstrap or a hosted native run.

At `ee7253f09`, the Linux x86-64 package checksum verified
(`a2747882b4cf5882dd68ed232f790d99ea0f4f1de3b6b1acca58ef07b0779e14`).
Both extracted verifiers passed: the worker test and the real Python
provenance probe using private CPython 3.11.16, uv 0.13.12 and the seeded
offline cache. A disk-backed private temp directory avoided the cache-copy
quota on `/dev/shm`. This was not an empty-cache bootstrap.

The isolated live-list comparison at the same commit found both supervisors
omitted the two retained-output counters at creation and reported zero once
settled. The decoded summaries matched after normalizing generated fields
and `model.api`. This does not establish unnormalized byte parity.

At `c77ea0f6c`, two checksum-verified Linux x86-64 packages were tested.
The `1.2.3` package (`835fd21f7050c9c78788c6741566f78cf39d956ba82962b50a562accf0004fe3`)
passed the extracted worker and seeded offline Python provenance verifiers.
The `0.10.5` package (`1e693237381316b3ab7db26d668cca693ddf5ca8a3f86998e0668d936ba6b97a`)
passed both packaged Chromium scripts: restart recovery, no-session cleanup,
and direct and alternate saved-session continuation. These are local results
from the same source commit, not checks of the same package bytes, a hosted
native rehearsal, or an empty-cache bootstrap.

At `6814297b3`, the Rust-free source archive with fixture catalogs verified as
`99f4e4ba6f2d0bbe9fa21c349263516368f88640e598a10b6fe48b711c530b53`.
All 40 bundled runtime files matched the pinned Git tree byte-for-byte. Vet
passed from the extracted tree, and the extracted `internal/types` tests
passed with a short private temp directory. This did not run the full Go suite
from the archive or exercise Python bootstrap.

At `44da01999`, the Rust-free source archive verified as
`6c574762ff1abe837e6d28031a2ae067afda902f210ac29cb9c4af634dedc34d`, and all
40 bundled Python runtime files matched the pinned tree. Vet and the full Go
suite passed from the extracted archive using a private existing Python
runtime and a loopback-only network namespace. A blocking uv shim recorded
no invocations. This did not verify first-time bootstrap.

At `f3c2d5c0c690aeecb0e80cb8f96decaaa8e34aa5`, a fresh `1.2.3` fixture-catalog
source archive verified as `e9345c3cf7240c0f2b1e520fd779d8bf3ba1156c8c35468a41c1279a3f929624`.
The extracted tree had no Rust build inputs. All 40 bundled runtime files
matched the commit, whose runtime tree also matched the Rust reference.
On Linux x86-64, `go vet ./...`, `go build ./cmd/beehive`, and the full Go test
suite passed from that extraction using a private existing Python runtime
and loopback-only networking. The first test run exposed two overlong Unix
socket paths; shortening the private test temp path resolved both. The uv
shim recorded no invocations. This was not a cold bootstrap, binary-package
rehearsal, or hosted run.

At `dcb85d393`, the local `1.2.3` fixture-catalog source archive verified as
`2d81af88e051fadfd09b6f9949fead34d2edd5797fd0d6e44972cd14ee01aef9`.
All six excluded Rust paths were absent and all 40 Python runtime files
matched the Go commit and Rust `22079bbbf` byte for byte. On Linux x86-64,
`go build ./...`, `go vet ./...`, and the full Go test suite passed from the
extracted tree with cached Go dependencies and a private pre-seeded Python
runtime. This did not test packaged binaries, first-time Python bootstrap,
the installer, or hosted targets.

At `28b17ffb8`, local `make package` built the Linux x86-64 `1.2.3` binary
archive with SHA-256 `81bd3f2e525b5a57f20aac217f80acc2925e668b84916f071f9a9c9a66aa72d3`.
The archive and executable hashes matched `binaries.json`. All 24 packaged
runtime files, 12 notices, both catalogs, and the root license and README
matched the checkout byte for byte. The extracted binary reported `1.2.3`
in a private environment. This did not verify worker startup, Python
bootstrap, browser behavior, the installer, or hosted release jobs.

At `b3f52ec2b`, a local Linux x86-64 `1.2.3` package built from a clean
`git archive` verified as
`b8294d6aa50b34ac4bc62ce3d1d920b3c85077fb088900fc33f57fbe4903d9c5`.
An independent Git-tree comparison checked complete file membership and
bytes for all 42 skills files, two workflow files, and three plugin files.
The archive used mode `0644` for those files and `0755` for directories.
From the same archive, the packaged Python verifier passed with cached
CPython 3.11.16 and both Chromium smoke scripts passed. The first worker
verification found the worker alive after the supervisor exited successfully;
two subsequent isolated reproductions passed. The original worker was cleaned
up, but the intermittent shutdown failure remains unresolved. An isolated
`--archive --no-daemon` installer run placed the payload and launcher and
seeded defaults; its Python bootstrap warned that the required managed Python
was unavailable offline. These are local Linux checks, not cold bootstrap or
hosted release evidence.

At `627bb8f7c`, the rebuilt Linux x86-64 `1.2.3` archive verified as
`838446dca71f3cbbf637b96c61abd3394263f4bee06b72af2ff47fbe5319cc85`.
The same extraction passed the supervised-worker verifier, the seeded Python
verifier (CPython 3.11.16), and both Chromium scripts. A separate private
`--archive --no-daemon` install of that archive succeeded and its launcher
reported `1.2.3`; its empty-cache bootstrap could not download managed Python
in the offline namespace. The shutdown change fixes reproduced duplicate
teardown; the cause of the earlier intermittent worker survival is still
unconfirmed. Full Go tests and vet passed at this code commit.

At `477ecfb51`, the Linux x86-64 `1.2.3` archive verified as
`db27959d1c4ed54bd66b322d769f936092230c2ee12f646ad731aed4baa7d03d`.
The same extraction passed the supervised-worker verifier, seeded Python
(CPython 3.11.16), and both Chromium scripts. The executable hash and bundled
assets matched the manifest or source, respectively. The Rust-free source
archive verified as `abae32601fabcb4f8612a5e5ea565b237c3914bb53fd17ce4bf9a3a539645356`
and built and passed vet offline after extraction. Full Go tests, vet, and
focused shutdown and recovery race tests passed; Linux ARM64 and both macOS
cross-builds passed compilation only. The owned Linux process-handle fix
covers a reproduced missing-start-ID failure, not a confirmed cause of the
earlier intermittent survivor. These checks do not establish native runtime
behavior on the other platforms or empty-cache bootstrap. The full Go suite
also passed from that extracted source archive with a private seeded Python.

At `f6fd1b935`, a fresh Linux x86-64 `1.2.3` archive verified as
`564ceb7b59b13f7e53e29c6c79b1e79453281c4688dfed993a117d1963d31cc3`.
The same extraction passed the supervised-worker check, seeded Python
(CPython 3.11.16), and both Chromium smoke scripts. Full Go tests and vet
passed at that commit. These checks did not use a live MCP service or test
cold Python bootstrap.

At `7c2cc0b34`, the Linux x86-64 `1.2.3` archive verified as
`f51132ffd1fe70f9d5c97a2d4ecc440477b6ed633dcd6a27de9aa1ca0653395d`.
The same archive passed the worker, seeded Python, and both browser checks.
The private offline installer and its launcher passed, but the installer
warned that it could not bootstrap managed Python from an empty cache.
Linux ARM64 and both macOS targets cross-compiled, without native execution.
The Rust-free source archive verified as
`26707ec43e0c255a7568092d83607bc0a6298763a7e31a064acb964125ae6287`.
Build and vet passed, and all 40 Python runtime files matched Rust and Go.
The full extracted-source Go suite passed with outbound networking blocked,
`uv` disabled (no invocations), and the pre-seeded Python mounted read-only.
The local four-platform archive set also passed `scripts/release/go_assets.py`:
all archive and executable checksums, target architectures, required contents,
and cross-platform catalog digests matched. An independent check matched all
24 packaged Python runtime files in each archive to the commit. The Linux
ARM64 and macOS x86-64 archives are ready for native verification; this check
ran no target binaries and neither uploaded nor published any assets.

At `0dbf05997`, Go began preserving readable lifecycle-failure diagnostics
without rewriting old transcripts. The full Go suite and vet passed. The
Rust-free archive (`482958309e5e42a5aa37173fa0e11b1d41f4206a7b2815782d5ef631cc5c2142`)
passed the full extracted-source suite with outbound network blocked and no
`uv` calls. All four local binary archives passed `go_assets.py`. The same
Linux x86-64 archive (`2e2dd52b091a2a24b273e801063e1f9740ea6b71cc851c913876710cbd76f507`)
passed worker, seeded Python, Chromium, and private installer and launcher
checks. The installer warned that it could not bootstrap Python offline.
All 24 packaged runtime files and 13 notices matched committed files on Linux
x86-64; no other target was executed and no assets were uploaded.

At `ef0c1259e`, the typed reader gained support for older lifecycle error
strings without rewriting stored history. The focused race tests, full Go
suite, and vet passed. The Rust-free source archive
(`6c91269de2a27d629e80641e4830ff46286ce6912d5275401591e79d6b276ff4`)
passed the full extracted-source suite with outbound networking blocked and
no `uv` calls. All four local binary archives passed `go_assets.py`. The
Linux x86-64 archive
(`3fd304b80ce42ba30889e8547d22c2863eb0424c593fd4f747d4381b457bfd00`)
passed worker, seeded Python, Chromium, and private installer and launcher
checks. The installer warned that it could not prepare Python offline.
These results do not establish cold bootstrap or native runtime behavior on
Linux ARM64 or macOS x86-64. No assets were uploaded.

At `6ee6e7d02`, `make check` passed both in the Go checkout and from the
checksum-verified Rust-free source archive
(`896d5b2be133caa1e57aabf69f6a8d61764613a133f23fca0045c3e109e61348`).
Both checks covered formatting, vet, full Go tests, and build with outbound
networking blocked and a private seeded Python runtime. Production Go code
was unchanged from the verified `ef0c1259e` binary candidate.

At `19f04076554574d6578e81b75cd822420f65fbf6`, the Linux x86-64 `1.2.3`
binary archive built with `make package` and verified as
`58d9a1e25d9ef06f7af16e7902569f806f52796af4e1f1337ff7d2bc24e720d2`.
The supervised-worker and packaged Python checks passed from the same
extraction in private environments with networking disabled. The first
worker check, which also isolated the PID namespace, reported a PID still
present after shutdown; a rerun without PID namespace isolation passed.
The first result's cause was not established. The Python check used uv
0.13.12, a seeded cache, and private CPython 3.11.16. This was not an
empty-cache bootstrap, browser run, hosted native run, or published release.

At `a0d6a32e47ce7b8a99065e20be8668e5423d1425`, one local Linux x86-64 `1.2.3`
archive built with `make package` verified as
`7a4a149298124af461773cf04136532162b5602ab885e2b3d042810e70cdb956`.
All 24 shipped Python runtime files and 12 dependency notices matched the
pinned tree byte for byte. The supervised-worker and packaged Python checks
passed from the same extraction in a private network namespace. Python used
uv 0.13.12, a seeded cache, and private CPython 3.11.16. With only loopback
enabled, both Chromium scripts passed against that same extracted binary:
daemon restart recovery, browser-owned `--no-session` cleanup, and direct
and alternate saved-session continuation. This combines local evidence on
one archive, not empty-cache bootstrap, hosted native, or publication proof.

At Go `46ddc1169` and Rust `22079bbbf`, private offline harnesses compiled
unchanged recovery-journal source with the relevant platform and queue
helpers. Both read the synthetic v1 and v2 fixtures with the same latest
worker state, queue lanes and suspension. Each implementation also read the
other's compacted output. Individual JSONL record bytes matched within each
record group; whole-file order is not guaranteed because Rust iterates maps
and Go sorts session IDs. Separate single-session torn-tail fixtures (ASCII
and incomplete UTF-8) repaired to identical full files. These checks did not
start workers or exercise writes with generated timestamps, concurrent
writers, or crash durability.

At Go `715275051` and Rust `22079bbbf`, an offline fixture created and
cancelled a five-minute job through each implementation's public cron store
API. Both used the same fixed times and single-file store layout. The
independently created and cancelled files matched after replacing only their
validated UUIDv4 job IDs. Each implementation also opened and cancelled the
other's unmodified created file; the resulting bytes matched the same-origin
cancellation without normalization. This did not exercise per-session
artifacts, claims, scheduler dispatch, or concurrent writes.

At Go `bf5077c89` and Rust `22079bbbf`, a follow-up fixture started both
stores from identical copies of the Go-created job. At its fixed due time,
both claimed it and persisted the same bytes except for the generated
UUIDv4 dispatch ID. Each store settled a copy of the other store's claim
at the same fixed time. Each result matched the corresponding same-origin
settlement byte for byte without normalization: one recorded run, no
pending claim. This exercised persisted claim and settlement, not the live
scheduler, job execution, per-session artifacts, or concurrent writers.

At Go `933b8fdca` and Rust `22079bbbf`, each implementation created one
fixed-time interval job in each of two registered session directories. Both
fresh stores opened both implementations' artifacts without any format
conversion. The two pairs of `scheduled-jobs.json` files matched byte for
byte after replacing only the generated UUIDv4 job IDs.

At the same commits, an independent single-file fixture recovered interrupted
claims at a fixed time. The recovered job objects matched, and the persisted
files matched byte for byte. The one-shot completed, the interval remained
active, and both recorded the interruption without changing counters or next
run times. The cancelled and untouched jobs were unchanged; all claims,
including one for a missing job, were removed. These tests did not run jobs,
exercise concurrent writers, or simulate interrupted multi-file writes.

## Cutover checklist

This checklist maps to PLAN.md's Compatibility requirements. A checked item records
only the stated historical local evidence, not current-candidate approval or general
byte parity. Unchecked items remain release decisions or verification work. The
commit IDs identify the tested snapshots; later changes require a fresh run.

### Remaining cutover matrix

macOS ARM64 runtime verification is waived for this cutover. The candidate
cross-build passed; this is compile evidence only. The waiver does not apply
to macOS x86-64 or Linux. For a manual, nonpublishing release rehearsal, set
`skip_macos_arm64_runtime: true`. This removes the macOS ARM64 runner from
that rehearsal; all four archives are still built. Tag-triggered releases
retain all native checks.

| Remaining work | Evidence status | Completion evidence |
| --- | --- | --- |
| CLI, environment, paths and permissions | Parity unknown beyond local vectors and smoke checks | Compare the remaining PLAN.md surface with Rust on the release candidate. |
| Persisted formats | Parity unknown beyond focused local comparisons | Compare the remaining listed formats, including unknown fields and ordering, with Rust. |
| Daemon, RPC, MCP, provider and web protocols | Parity unknown beyond focused local comparisons | Compare accepted versions and remaining variants with their counterparts. |
| Python runtime bootstrap | Unknown; copied runtime used locally | Verify first-time bootstrap in isolation on the release candidate. |
| Packaged worker, Python and browser checks | Local historical evidence only | Rerun the two packaged verifiers and two browser scripts on the release candidate. |
| Native platform and release gates | Hosted results pending; workflow configuration is not evidence | Inspect successful native CI and release verification for the actual candidate and targets listed below. |
| Source and release policy | Decision pending | Review Homebrew, legacy packaging and notices; explicitly approve cutover before removing Rust. |

The checklist below records the scope and existing evidence for each row; none
of the historical local results substitutes for candidate or hosted verification.

### Where to inspect candidate evidence

Use the workflow run for the exact candidate commit (and release tag where
applicable); inspect each matrix job's conclusion and logs, not just the workflow
configuration. These are evidence sources, not claims that any run passed:

| Gate | Workflow evidence | Limit |
| --- | --- | --- |
| Rust-free source and Linux x64 package | `ci.yml`: `go`, especially “Build, test, and verify the Go release without the Rust tree” | Uses a fixture catalog and temporary source/package archives; these are not uploaded release assets. |
| Packaged worker and Python on other native targets | `ci.yml`: each `go-native-worker` matrix job | Jobs build temporary native packages; check all three runner results. |
| Web bundle and browser lifecycle | `ci.yml`: `web`; `release.yml`: Linux x64 `verify-native` browser step | These cover the named browser scripts, not all web protocol variants. |
| Four release archives and native checks | `release.yml`: each `build` and `verify-native` matrix job, then `promote` | Tag runs upload `artifacts-<platform>` with archive, checksum and `binaries.json`; verify the downloaded archive checksum and each native job log. `promote` publishes archive checksums and provenance attestations, but provenance alone does not prove tests passed. |

A manual `release.yml` run at the candidate commit with a candidate version
rehearses the same archive build and native checks without promotion. Its
artifacts are separate from the archives rebuilt by a later tag run; inspect
both runs rather than treating rehearsal checksums as published-asset evidence.

CI does not establish the remaining Rust/Go differential parity or approve the
source and release policy. Record those separately against the same candidate.

### CLI and environment

- [x] Batch101 compared 66 exact CLI vectors against prebuilt Rust and Go
  0.10.5 binaries. This records the tested binaries, not release-candidate coverage.
- [x] Local Linux x86-64: the extracted package at `1a8fcc90d` reported its
  version and exposed bundled skills. The source-export rehearsal at `43be0a8d4`
  also built and packaged without Rust inputs (see Go-only source rehearsal above).
- [ ] On the release candidate, verify the remaining PLAN.md CLI flags and
  subcommands, exit codes, environment variables, paths, and permissions against
  Rust; the version and skills smoke checks do not cover that surface.

### Persisted formats

- [x] Local Linux x86-64: focused Rust/Go comparisons exercised saved-session
  replay and restart, compaction, and billing; the full Go suite and vet passed at
  `4ef1ec1bb`. `internal/types/testdata/captured-shapes.jsonl` is the relocated
  captured-shapes fixture, not a complete format corpus.
- [ ] Verify read/write compatibility for the remaining PLAN.md formats: settings,
  harness state, scheduled jobs, worker records, recovery journals, auth store,
  inbox, and kernel state manifests, including unknown fields and ordering. The
  focused comparisons do not establish byte compatibility for all saved data.
- [x] Auth-store numeric parsing and canonical output now match the 54-case
  `internal/core/testdata/serde-json-numbers.jsonl` corpus captured from
  `serde_json` 1.0.154. Offline differential checks matched 5,041 parser cases
  and 199,890 finite float encodings. A separate regression verifies that an
  invalid number is rejected even when its key is later overwritten, while valid
  duplicates retain the last value at the first key position. These checks do
  not establish general auth-store byte parity.

### Protocols

- [x] Local Linux x86-64: focused Rust/Go comparisons exercised ACP; focused race
  tests passed at `4ef1ec1bb`. The packaged worker verifier passed at `f096d0b31`
  in the local Rust-free package rehearsal above.
- [x] At `bf50d6de6`, an in-process matrix verified that the public supervisor
  accepts `beehive.daemon` version 7 and rejects versions 6 and 8 and invalid
  envelopes. The private worker does not negotiate that version; the matrix
  checked that it still requires the worker identity. This is not a cross-binary
  integration run.
- [x] Local Linux x86-64: `list --socket <private socket> --json` returned
  an empty session list in both directions, with the Go CLI paired with a
  prebuilt Rust supervisor and the Rust CLI paired with a Go supervisor built
  during the `bba00a0e2` batch. Both supervisors used throwaway state with the
  web listener disabled. Only the empty-list command was exercised.
- [x] Local Linux x86-64: using Go built from `84d75fe4d` and the same prebuilt
  Rust reference, all four client/supervisor combinations returned equivalent
  parsed JSON for `list --all --json` and `sessions --all --json` with a saved
  version-3 session. `schedule list --json` also returned an empty job list
  in all four combinations. No worker started.
- [x] At `9f6e2a711`, all eight `list --all --json` and `sessions --all --json`
  runs across the four Rust/Go client and supervisor combinations produced
  byte-identical stdout, empty stderr, and exit status 0 for one fixed saved
  session. The prebuilt Rust binary was unchanged. This does not cover live or
  attached sessions, or all JSON values.
- [x] At `1f8deec0e`, both isolated supervisors created a live Faux worker.
  Native and cross-binary `list` and `list --json` succeeded and matched on
  the same supervisor after state settled. The supervisors still differed in
  JSON field order, and no prompt or session attachment was exercised.
- [x] A private wire client created, attached to, and detached from a Faux
  worker on both the Rust reference and Go `1f8deec0e`. Both returned an empty
  replay and reported one attached client. This was not a cross-binary client
  test; delivery after attach and the client count after detach were not checked.
- [x] At `52a2d65e9`, a private wire client replayed two saved messages in order,
  detached, and attached again with a matching typed cursor on both supervisors.
  Both reported a complete replay. This did not exercise native cross-binary
  clients or replay of intervening events. Live-list outputs matched byte for
  byte for both clients on each supervisor, but the Go list included two zero
  context-health counters absent from the tested Rust snapshot.
- [x] A follow-up private wire experiment reused the Go `52a2d65e9` fixture
  binary and prebuilt Rust reference. A detached rename advanced the cursor from
  0 to 1 on both; attach with the old cursor reported `event_replay_not_available`
  and returned both saved messages and the new summary name. No intervening
  event was replayed. This did not exercise native clients.
- [x] At `51e54d43d`, a private protocol-v7 wire client negotiated
  `attach_snapshot,event_sequence` and observed one live rename event on both
  the prebuilt Rust supervisor and the Go supervisor. The active session ID
  and cursor generation stayed fixed, and the sequence advanced by one. This
  was an isolated Faux worker test, not a native cross-binary client test.
- [x] In private PID and network namespaces, the native Go ACP client built
  from `25e45130b` loaded saved history through the prebuilt Rust supervisor.
  The Rust ACP client initially returned `Unknown session` against the Go
  supervisor with an explicit session directory. Reading the flattened create
  scope fixed the reverse direction. A retest built from committed Go
  `b2becb75b` passed in both directions: each client loaded the saved session
  and received the seeded history without replacing the supervisor. The Go
  handler regression checks directory and CWD filtering. No prompts were sent.
- [ ] Verify remaining RPC, MCP, provider HTTP, and web protocol variants,
  including live-list byte parity across supervisors and additional native ACP
  operations beyond saved-session loading.

### Python runtime and web

- [x] Local Linux x86-64: both packaged verifiers passed at `8806ca6fc`, with
  Python offline. The worker verifier passed at `f096d0b31`; Python was not run
  in that rehearsal. Both browser scripts passed at `1a8fcc90d`, including
  browser-owned `--no-session` and direct and alternate saved-session continuation. Chromium restart,
  no-session, direct, and alternate checks also passed at `ad1f7ef66`.
  At `d9c92f08b`,
  `web/e2e/restart.mjs` timed out once, then passed a diagnostic run and an
  unmodified rerun.
- [x] Local Linux x86-64 candidate `7c2cc0b34`: both packaged verifiers and
  both Chromium scripts passed on the same checksum-verified archive. The
  Python verifier used a pre-seeded cache; cold bootstrap remains open.
- [ ] Verify first-time Python runtime bootstrap on the release candidate in an
  isolated environment with no copied runtime or cache. The offline copied-runtime
  checks above do not exercise bootstrap. Against a checksum-verified extracted
  native package, run `python3 -B scripts/release/verify_packaged_kernel.py
  /absolute/path/to/extracted/beehive` without `--offline`, `--uv-cache-dir`, or
  `--uv-python-install-dir`, with a short private `TMPDIR` and a usable `uv` on
  `PATH`. The verifier creates private home, XDG, cache, managed-Python and kernel
  paths and invokes the packaged binary with a Faux provider; it checks the runtime,
  compact skill and virtual-environment provenance. Bootstrap requests managed
  Python 3.11, seeds the venv and installs runtime dependencies, so an empty cache
  needs network access. `BEEHIVE_OFFLINE=1` disables Beehive package-network
  operations; it does not set `UV_OFFLINE`. Capture the result and package checksum for the actual
  candidate; a seeded or failed run is not cold-bootstrap evidence.
- [ ] Hosted native pending: confirm packaged worker and Python results on Linux
  ARM64 and macOS x86-64. The `go-native-worker` job in `.github/workflows/ci.yml`
  configures these runners; configuration is not a result. macOS ARM64 runtime
  verification is waived for this cutover.

### Release and source cutover

- [x] Local Linux x86-64: at `c38b2569e`, the checksum-verified Rust-free source
  archive passed vet, tests, and build. At `1a8fcc90d`, a checksum-verified
  Rust-free source archive built a package that passed the smoke checks above.
  Cross-builds passed, but are not native execution evidence. At `f096d0b31`,
  a local Rust-free package rehearsal verified source and binary checksums and
  passed the packaged worker verifier, without running Python.
- [x] The seven asset moves listed above are applied. `.github/workflows/ci.yml`
  assembles and verifies a Rust-free source archive; `.github/workflows/release.yml`
  configures `verify-native` for four targets and makes `promote` depend on it.
  These are configured gates, not verified hosted runs.
- [ ] Hosted native pending: verify `verify-native` results for all required targets
  (macOS ARM64 runtime waived for this cutover; its archive still ships),
  including checksums, version, worker, Python, installer and launcher; Linux x64
  additionally runs the packaged browser scripts. The tag matrix maps Linux x64 to
  `ubuntu-24.04`, Linux ARM64 to `ubuntu-24.04-arm`, macOS ARM64 to `macos-15`,
  and macOS x64 to `macos-15-intel`. The CI source archive is a separate fixture
  build; the release matrix verifies downloaded binary artifacts, not that source
  archive. Require results for the actual release candidate, not merely successful
  cross-builds.
- [ ] Decide whether the unpublished Go Homebrew source candidate belongs in the
  release; review legacy Rust source archive/packager mode and dependency notices
  for the release candidate. At `197342182`, all 12 bundled notice files matched
  their source files locally. The current release workflow does not publish that
  source archive.
- [ ] Retain the Rust reference until cutover is explicitly approved. Local
  verification alone does not authorize a push, release, or reference removal.

## Suspected Rust bugs

- `crates/bh-daemon/src/revival_gate.rs::revival_veto` returns no veto when `busy_recorded_at` is absent, despite the comment saying missing evidence cannot prove freshness. Rust journal records with no `recordedAt` are skipped, so the boot can still revive without busy evidence; the Go port preserves that behavior. Verify the intended policy before changing Rust and Go together.
- `crates/bh-daemon/src/session_input_pause.rs::InputPauseTable::release` maps both wrong-client and wrong-session releases to `OwnedByAnotherClient`. The Go port now matches that wire outcome; verify whether the generic error is intentional before changing Rust diagnostics.
