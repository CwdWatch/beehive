#!/usr/bin/env python3
"""Assemble the beehive release artifact (kernel packaging).

Ports the TS release packaging (scripts/assemble-release-archives.mjs +
packages/coding-agent/scripts/copy-binary-assets.mjs) to this repo's layout:

  <out-dir>/beehive-<version>-<platform>/     staged exe-adjacent layout
  <out-dir>/beehive-<version>-<platform>.tar.gz
  <out-dir>/binaries.json                          release manifest (version pin)
  <out-dir>/SHA256SUMS                             integrity sums for the artifacts

The staged layout is the exe-adjacent packaging the binary resolves at
runtime (BEEHIVE_PACKAGE_DIR override, else the directory of the executable):

  beehive            the binary (mode 755)
  package.json           version manifest ({"version": <version>, piConfig})
  README.md
  LICENSE
  models.bundled.json       bundled catalog assets (spec §3.2 layer 2),
  mcp-services.bundled.json staged beside the executable
  beehive-runtime/   the kernel runtime sidecar (dev caches excluded)
  skills/                built-in skills
  workflows/ plugins/    default workflows and plugins install-rust.sh seeds into ~/.beehive
  docs/                  user-facing docs

The packer stages a prebuilt Go binary, verifies its version on native builds,
and writes installer-compatible archives. Cross-built binaries use the version
stamped by the Go build step. No network publishing happens here.

`--catalog-assets <dir>` supplies the generated bundled catalog assets
(scripts/release/bundle_catalog.py generates them); the packer hard-fails
without VALIDATED assets (version gates + the transport-tuple and service
minimums in bundle_catalog.py).
"""

import argparse
import hashlib
import json
import os
import platform
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

sys.path.insert(0, str(ROOT / "scripts" / "release"))
from bundle_catalog import BUNDLED_CATALOG_FILES, validate_bundled_catalog_dir  # noqa: E402
from release.go_assets import GO_LICENSE_FILES, GO_TARGETS, REQUIRED_DIRS, REQUIRED_FILES  # noqa: E402

RUNTIME_EXCLUDED_NAMES = {"test", "uv.lock"}
RUNTIME_EXCLUDED_SUFFIXES = ()


# The TS copy-binary-assets exclusion set: development caches never ship and
# the staging walk rejects them (a stale .venv must not ride the artifact).
EXCLUDED_NAMES = {
    "node_modules",
    ".venv",
    "__pycache__",
    ".pytest_cache",
    ".ruff_cache",
    ".mypy_cache",
    ".git",
    ".DS_Store",
}
EXCLUDED_SUFFIXES = (".pyc", ".egg-info")

# Tree assets copied with the exclusion filter; everything else is a single file.
TREE_ASSETS = ("beehive-runtime", "skills", "workflows", "plugins")


def parse_args(argv):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--version", required=True, help="release version")
    parser.add_argument("--binary", type=Path, required=True, help="prebuilt Go binary")
    parser.add_argument("--out-dir", type=Path, help="output directory (default: target/release-package)")
    parser.add_argument("--platform", help="platform tag (default: derived from this machine)")
    parser.add_argument("--root", type=Path, default=ROOT,
                        help="package assets from this tree (default: the repo root)")
    parser.add_argument("--catalog-assets", type=Path, default=None,
                        help="directory with models.bundled.json + "
                             "mcp-services.bundled.json (see "
                             "scripts/release/bundle_catalog.py)")
    args = parser.parse_args(argv)
    return args


def release_platform():
    machine = platform.machine().lower()
    arch = {"x86_64": "x64", "amd64": "x64", "aarch64": "arm64", "arm64": "arm64"}.get(machine, machine)
    system = platform.system().lower()
    if system not in ("linux", "darwin"):
        raise SystemExit(f"error: unsupported release platform: {system}")
    return f"{system}-{arch}"


def include_path(relative, extra_excluded_names=frozenset(), extra_excluded_suffixes=()):
    parts = Path(relative).parts
    return not any(
        part in EXCLUDED_NAMES
        or part in extra_excluded_names
        or part.endswith(EXCLUDED_SUFFIXES)
        or part.endswith(extra_excluded_suffixes)
        for part in parts
    )


def copy_tree(source, target, extra_excluded_names=frozenset(),
              extra_excluded_suffixes=()):
    """Copy an asset tree, rejecting symlinks and excluded entries (the TS
    `includeBinaryAsset` filter: a stale `.venv` or cache never ships, and an
    unexpected symlink fails the packaging instead of riding the artifact).

    `extra_excluded_*` widen the exclusion set for one asset (the runtime's
    dev-only files).
    """
    if not source.is_dir():
        raise SystemExit(f"error: missing packaging asset directory: {source}")

    def walk(source_dir, relative):
        for entry in sorted(source_dir.iterdir(), key=lambda item: item.name):
            entry_relative = relative / entry.name
            if not include_path(entry_relative, extra_excluded_names, extra_excluded_suffixes):
                continue
            if entry.is_symlink():
                raise SystemExit(f"error: unexpected symlink in binary assets: {entry}")
            destination = target / entry_relative
            if entry.is_dir():
                destination.mkdir(parents=True, exist_ok=True)
                walk(entry, entry_relative)
            elif entry.is_file():
                shutil.copy2(entry, destination)

    target.mkdir(parents=True, exist_ok=True)
    walk(source, Path("."))


def resolve_catalog_assets(args):
    """The bundled catalog assets (spec §3.2 layer 2): the packer
    hard-fails without validated assets — generate them first (network for
    CI, a local catalog checkout, or the offline --fixture snapshot) via
    scripts/release/bundle_catalog.py."""
    if args.catalog_assets is None:
        raise SystemExit(
            "error: missing bundled catalog assets: run "
            "`python3 scripts/release/bundle_catalog.py generate "
            "--catalog-dir <beehive-catalog>` (CI: --network; offline "
            "builds: --fixture) and pass --catalog-assets <dir>"
        )
    validate_bundled_catalog_dir(args.catalog_assets)
    return args.catalog_assets


def stage(root, binary, version, stage_dir, catalog_assets, binary_name):
    stage_dir.mkdir(parents=True)
    staged_binary = stage_dir / binary_name
    shutil.copy2(binary, staged_binary)
    staged_binary.chmod(0o755)
    # The bundled catalog assets ride beside the executable (the runtime's
    # <packageDir>/models.bundled.json resolution).
    for name in BUNDLED_CATALOG_FILES:
        shutil.copy2(catalog_assets / name, stage_dir / name)
    for name in TREE_ASSETS:
        if name == "beehive-runtime":
            copy_tree(root / name, stage_dir / name,
                      extra_excluded_names=RUNTIME_EXCLUDED_NAMES,
                      extra_excluded_suffixes=RUNTIME_EXCLUDED_SUFFIXES)
        else:
            copy_tree(root / name, stage_dir / name)
    shutil.copy2(root / "README.md", stage_dir / "README.md")
    # The license ships with the binary (TS binaryAssets keeps LICENSE beside
    # it; the release pipeline packages it the same way).
    shutil.copy2(root / "LICENSE", stage_dir / "LICENSE")
    for name in GO_LICENSE_FILES:
        destination = stage_dir / name
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(root / name, destination)
    # Record the version beside the binary.
    (stage_dir / "package.json").write_text(
        json.dumps(
            {
                "name": "beehive",
                "version": version,
                "description": "Beehive: the RLM coding agent (Go build)",
                "bin": {"beehive": binary_name},
                "piConfig": {"name": "beehive", "configDir": ".beehive"},
            },
            indent=2,
        )
        + "\n"
    )


def validate(stage_dir, version, binary_name):
    for name in REQUIRED_DIRS:
        if not (stage_dir / name).is_dir():
            raise SystemExit(f"error: missing binary asset directory: {name}")
    for name in REQUIRED_FILES:
        path = stage_dir / (binary_name if name == "beehive" else name)
        if not path.is_file():
            raise SystemExit(f"error: missing binary asset: {path.name}")
    if not os.access(stage_dir / binary_name, os.X_OK):
        raise SystemExit(f"error: staged {binary_name} is not executable")
    for path in sorted(stage_dir.rglob("*")):
        if path.is_symlink():
            raise SystemExit(f"error: unexpected symlink in binary assets: {path}")
        if not include_path(path.relative_to(stage_dir)):
            raise SystemExit(f"error: unexpected binary asset: {path}")


def pin_version(binary, stage_dir, version, binary_name):
    """Two-sided version pin: the compiled-in version (probed with the
    manifest resolution pointed at an empty dir) and the staged manifest must
    both equal the requested release version."""
    with tempfile.TemporaryDirectory() as empty:
        probe = subprocess.run(
            [str(binary), "--version"],
            capture_output=True,
            text=True,
            env={**os.environ, "BEEHIVE_PACKAGE_DIR": empty},
        )
    if probe.returncode != 0:
        raise SystemExit(f"error: beehive --version failed: {probe.stderr.strip()}")
    compiled = probe.stdout.strip()
    if compiled != version:
        raise SystemExit(
            f"error: version pin mismatch: binary reports {compiled!r}, release "
            f"version is {version!r}; rebuild the binary or pass --version {compiled}"
        )
    # The staged copy resolves the packaged manifest (exe-adjacent
    # package.json): it must report the same pinned version.
    probe = subprocess.run(
        [str(stage_dir / binary_name), "--version"],
        capture_output=True,
        text=True,
        env={**os.environ, "BEEHIVE_PACKAGE_DIR": str(stage_dir)},
    )
    if probe.returncode != 0:
        raise SystemExit(f"error: staged {binary_name} --version failed: {probe.stderr.strip()}")
    staged = probe.stdout.strip()
    if staged != version:
        raise SystemExit(
            f"error: staged manifest version mismatch: {staged!r} != {version!r}"
        )


def sha256_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def write_tar(stage_dir, output):
    entries = sorted(path for path in stage_dir.rglob("*"))
    # gzip default level 6 (the system `tar -czf` the TS packaging uses).
    with tarfile.open(output, "w:gz", compresslevel=6) as tar:
        for path in entries:
            tar.add(path, arcname=str(path.relative_to(stage_dir)), recursive=False)
    with tarfile.open(output) as tar:
        listed = sorted(name for name in tar.getnames() if name.strip())
    expected = sorted(
        str(path.relative_to(stage_dir))
        for path in stage_dir.rglob("*")
        if path.is_file() or path.is_dir()
    )
    if listed != expected:
        missing = set(expected) - set(listed)
        extra = set(listed) - set(expected)
        raise SystemExit(
            f"error: archive listing mismatch (missing {sorted(missing)}, unexpected {sorted(extra)})"
        )


def main(argv=None):
    args = parse_args(argv)
    root = args.root.resolve()
    version = args.version
    tag = args.platform or release_platform()
    if (not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-beta[0-9A-Za-z.-]*)?", version)
            or tag not in GO_TARGETS):
        raise SystemExit("error: invalid Go release version or target platform")
    binary_name = "beehive"
    out_dir = (args.out_dir or root / "target" / "release-package").resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    stage_dir = out_dir / f"beehive-{version}-{tag}"

    binary = args.binary.resolve()
    if not binary.is_file():
        raise SystemExit(f"error: binary not found: {binary}")

    if stage_dir.exists():
        shutil.rmtree(stage_dir)
    if args.catalog_assets is None:
        # These are the same catalog bytes compiled into the Go binary.
        with tempfile.TemporaryDirectory() as catalogs:
            catalog_assets = Path(catalogs)
            for name in BUNDLED_CATALOG_FILES:
                source = name.replace(".bundled.json", ".json")
                shutil.copyfile(root / "catalog" / source, catalog_assets / name)
            stage(root, binary, version, stage_dir, catalog_assets, binary_name)
    else:
        catalog_assets = resolve_catalog_assets(args)
        stage(root, binary, version, stage_dir, catalog_assets, binary_name)
    validate(stage_dir, version, binary_name)
    if tag == release_platform():
        pin_version(binary, stage_dir, version, binary_name)

    archive = out_dir / f"{stage_dir.name}.tar.gz"
    if archive.exists():
        archive.unlink()
    write_tar(stage_dir, archive)

    archive_sha = sha256_file(archive)
    executable_sha = sha256_file(stage_dir / binary_name)
    manifest = {
        "version": f"v{version}",
        "binaries": [
            {
                "platform": tag,
                "file": archive.name,
                "sha256": archive_sha,
                "executableSha256": executable_sha,
            }
        ],
    }
    manifest["binaries"][0].update(version=f"v{version}", target=GO_TARGETS[tag])
    (out_dir / "binaries.json").write_text(json.dumps(manifest, indent=2) + "\n")
    checksum = f"{archive_sha}  {archive.name}\n"
    (out_dir / "SHA256SUMS").write_text(checksum)
    (out_dir / f"{archive.name}.sha256").write_text(checksum)

    print(f"Created {archive}")
    print(f"Created {out_dir / 'binaries.json'}")
    print(f"Created {out_dir / 'SHA256SUMS'}")
    print(f"Staged layout at {stage_dir}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
