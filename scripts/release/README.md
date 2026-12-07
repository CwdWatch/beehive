# Release publication

`.github/workflows/release.yml` builds the Go binary on pushes to `main` and on
stable (`vX.Y.Z`) and beta (`vX.Y.Z-beta*`) tags. A main push only builds; it
does not create a tag or publish a release. On a tag, the workflow validates
the tag, audits Go dependencies, and packages four targets: Linux and macOS,
each for amd64 and arm64. Each package is an installer-compatible tarball with a
per-archive SHA-256 sidecar and a `binaries.json` manifest.

Each archive must pass the supervised-worker and bundled-Python checks on its
native platform before promotion. Then `scripts/release/go_assets.py` verifies the
complete matrix, tag and target metadata, archive and executable checksums,
and executable presence. It collects the tarballs and sidecars and writes a
merged `manifest.json` and `SHA256SUMS`. The workflow attests the tarballs and
attaches those files to the GitHub release for the original tag. Beta tags are
prereleases; stable tags are not. This workflow does not publish to R2 or move
a rolling `nightly` tag.

A manual `release.yml` workflow run can rehearse the same build and native
verification without promotion. Select the candidate commit as the workflow ref
and supply a version such as `v1.2.3-beta1`. The run uploads its four archives
as workflow artifacts, but cannot publish or attest a release, even if its ref
is a tag. Inspect all native job logs and the artifact checksums. A later tag
run rebuilds its own artifacts, so the rehearsal does not verify the exact bytes
that the tag run will publish; the tag run verifies those separately.

## Manual-run evidence

On the workflow run page, record the run URL, attempt, selected ref and resolved
commit SHA. Inspect the conclusion and logs for each `verify-native` matrix job
in that attempt. Download the four `artifacts-<platform>` artifacts from the
same run and record the SHA-256 from each archive's sidecar; check each sidecar
against its downloaded archive. The native job logs show whether the archive
checksum and platform checks passed. Record failed, skipped, or missing jobs as
such rather than treating an incomplete matrix as a successful rehearsal.

These records support manual review, not independent provenance: the checksum
sidecars are build artifacts, and there is no single durable record binding each
native job's final conclusion to the digest it checked. A later tag run builds
and verifies its own archives; the manual run does not verify those bytes.

## Installer handoff

The supported `install-rust.sh` entry point keeps its historical name. It
selects `beehive-<version>-<platform>.tar.gz` and checks the per-archive SHA-256
sidecar for downloads; it does not need Cargo or the release manifest. A
release mirror can set `BEEHIVE_DOWNLOAD_BASE_URL`.

The Homebrew files under `packaging/homebrew/` are unpublished drafts. The Rust
formula expects a source archive that the Go tag workflow does not produce.
Do not use the formula or cask for Go releases. The optional desktop wrapper
is installed from a checkout with `make desktop`, not from a binary tarball.

## Local validation

Run the focused asset-promotion tests without publishing or network access:

```sh
python3 -B -m unittest scripts.release.test_go_assets
```

For a local Go build, use the workflow's module mode:

```sh
GOFLAGS=-mod=mod go build -o /dev/null ./cmd/beehive
```

The repository also contains Rust-era packaging and publication helpers. They
are not the Go tag promotion path described above; in particular,
`release-publish.yml` is not called by the current `release.yml`.
