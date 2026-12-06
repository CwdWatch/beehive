# Release publication

`.github/workflows/release.yml` builds the Go binary on pushes to `main` and on
stable (`vX.Y.Z`) and beta (`vX.Y.Z-beta*`) tags. A main push only builds; it
does not create a tag or publish a release. On a tag, the workflow validates
the tag, audits Go dependencies, and packages four targets: Linux and macOS,
each for amd64 and arm64. Each package is an installer-compatible tarball with a
per-archive SHA-256 sidecar and a `binaries.json` manifest.

After all four builds succeed, `scripts/release/go_assets.py` verifies the
complete matrix, tag and target metadata, archive and executable checksums,
and executable presence. It collects the tarballs and sidecars and writes a
merged `manifest.json` and `SHA256SUMS`. The workflow attests the tarballs and
attaches those files to the GitHub release for the original tag. Beta tags are
prereleases; stable tags are not. This workflow does not publish to R2 or move
a rolling `nightly` tag.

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
