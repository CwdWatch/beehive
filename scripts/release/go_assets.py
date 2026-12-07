"""Verify and collect the per-platform Go release artifacts."""

import argparse
import hashlib
import json
import shutil
import struct
import tarfile
from pathlib import Path


GO_TARGETS = {
    "darwin-arm64": "aarch64-apple-darwin",
    "darwin-x64": "x86_64-apple-darwin",
    "linux-arm64": "aarch64-unknown-linux-gnu",
    "linux-x64": "x86_64-unknown-linux-gnu",
}


CATALOG_FILES = ("models.bundled.json", "mcp-services.bundled.json")
GO_LICENSE_FILES = (
    "licenses/github.com/google/uuid/LICENSE",
    "licenses/github.com/pelletier/go-toml/v2/LICENSE",
    "licenses/golang.org/x/net/LICENSE", "licenses/golang.org/x/net/PATENTS",
    "licenses/golang.org/x/sys/LICENSE", "licenses/golang.org/x/sys/PATENTS",
    "licenses/golang.org/x/term/LICENSE", "licenses/golang.org/x/term/PATENTS",
    "licenses/golang.org/x/text/LICENSE", "licenses/golang.org/x/text/PATENTS",
    "licenses/gopkg.in/yaml.v3/LICENSE", "licenses/gopkg.in/yaml.v3/NOTICE",
)


# Required assets after staging (TS validateBinaryAssets + the bundled
# catalog assets the catalog spec §3.2 layer 2 requires): the kernel sidecar
# must carry its manifest and the REPL entry point, and the bundled catalog
# assets must sit beside the executable.
REQUIRED_FILES = (
    "beehive",
    "package.json",
    "README.md",
    "LICENSE",
    *CATALOG_FILES,
    "beehive-runtime/pyproject.toml",
    "beehive-runtime/src/rlm/__init__.py",
    "beehive-runtime/src/rlm/repl.py",
    "beehive-runtime/src/rlm/bash.py",
    "beehive-runtime/src/rlm/factory.py",
    "beehive-runtime/src/rlm/harness.py",
)
REQUIRED_DIRS = ("beehive-runtime/src/rlm", "skills", "workflows", "plugins")


def matches_executable_target(header: bytes, platform: str) -> bool:
    system, arch = platform.split("-")
    if system == "linux":
        # ELF64 little-endian (System V or Linux ABI); e_type, e_machine, e_version.
        machine = {"x64": 62, "arm64": 183}[arch]
        if len(header) < 64 or header[:7] != b"\x7fELF\x02\x01\x01" or header[7] not in (0, 3):
            return False
        kind, actual_machine, version = struct.unpack_from("<HHI", header, 16)
        return kind in (2, 3) and actual_machine == machine and version == 1
    # Thin 64-bit little-endian Mach-O; cputype and MH_EXECUTE filetype.
    cpu = {"x64": 0x01000007, "arm64": 0x0100000C}[arch]
    if len(header) < 32 or header[:4] != b"\xcf\xfa\xed\xfe":
        return False
    actual_cpu, _, kind = struct.unpack_from("<III", header, 4)
    return actual_cpu == cpu and kind == 2


def verify_payload(archive: Path, version: str, platform: str) -> dict[str, str]:
    """Check the same installed layout as the packager without extracting files."""
    required_files = (*REQUIRED_FILES, *GO_LICENSE_FILES)
    required = set(required_files) | set(REQUIRED_DIRS)
    with tarfile.open(archive, "r:gz") as tar:
        members = {}
        seen = set()
        for member in tar:
            if member.name in seen:
                raise ValueError(f"{archive.name}: duplicate release member {member.name}")
            seen.add(member.name)
            if member.name in required:
                members[member.name] = member
        for name in required_files:
            if name not in members or not members[name].isfile():
                raise ValueError(f"{archive.name}: missing release file {name}")
        for name in REQUIRED_DIRS:
            if name not in members or not members[name].isdir():
                raise ValueError(f"{archive.name}: missing release directory {name}")
        with tar.extractfile(members["package.json"]) as stream:
            package = json.load(stream)
        if (not isinstance(package, dict) or package.get("version") != version
                or package.get("bin") != {"beehive": "beehive"}):
            raise ValueError(f"{archive.name}: package.json does not match release version or executable")
        executable = members["beehive"]
        if not executable.mode & 0o111:
            raise ValueError(f"{archive.name}: beehive is not executable")
        digests = {}
        for name in sorted(("beehive", *CATALOG_FILES), key=lambda name: members[name].offset):
            with tar.extractfile(members[name]) as stream:
                if name == "beehive":
                    if not matches_executable_target(stream.read(64), platform):
                        raise ValueError(f"{archive.name}: executable does not match {platform}")
                    stream.seek(0)
                digests[name] = hashlib.file_digest(stream, "sha256").hexdigest()
        return digests


def collect(incoming: Path, output: Path, version: str) -> None:
    if not version.startswith("v") or len(version) == 1:
        raise ValueError(f"expected a v-prefixed release tag, got {version!r}")
    expected = {f"artifacts-{platform}" for platform in GO_TARGETS}
    directories = {path.name for path in incoming.iterdir() if path.is_dir()}
    if directories != expected:
        raise ValueError(
            f"release matrix mismatch: missing {sorted(expected - directories)}, "
            f"unexpected {sorted(directories - expected)}"
        )

    binaries, files, checksums = [], [], []
    catalog_digests = {}
    for platform, target in GO_TARGETS.items():
        folder = incoming / f"artifacts-{platform}"
        manifest = json.loads((folder / "binaries.json").read_text(encoding="utf-8"))
        if not isinstance(manifest, dict):
            raise ValueError(f"{platform}: expected a release manifest object")
        entries = manifest.get("binaries")
        if manifest.get("version") != version or not isinstance(entries, list) or len(entries) != 1:
            raise ValueError(f"{platform}: expected one binary for {version}")
        (entry,) = entries
        name = f"beehive-{version[1:]}-{platform}.tar.gz"
        if not isinstance(entry, dict) or any(entry.get(key) != value for key, value in {
            "version": version, "platform": platform, "target": target, "file": name,
        }.items()):
            raise ValueError(f"{platform}: release manifest entry does not match expected target and tag")
        archive, sidecar = folder / name, folder / f"{name}.sha256"
        with archive.open("rb") as stream:
            digest = hashlib.file_digest(stream, "sha256").hexdigest()
        checksum = f"{digest}  {name}\n"
        if entry.get("sha256") != digest or sidecar.read_bytes() != checksum.encode("ascii"):
            raise ValueError(f"{platform}: archive checksum mismatch")
        payload_digests = verify_payload(archive, version[1:], platform)
        if entry.get("executableSha256") != payload_digests["beehive"]:
            raise ValueError(f"{platform}: executable checksum mismatch")
        for catalog in CATALOG_FILES:
            digest = payload_digests[catalog]
            if catalog_digests.setdefault(catalog, digest) != digest:
                raise ValueError(f"{platform}: {catalog} differs from the other release platforms")
        binaries.append(entry)
        files.extend((archive, sidecar))
        checksums.append(checksum)

    output.mkdir()
    for path in files:
        shutil.copyfile(path, output / path.name)
    (output / "manifest.json").write_text(
        json.dumps({"version": version, "binaries": binaries}, indent=2) + "\n", encoding="utf-8"
    )
    (output / "SHA256SUMS").write_text("".join(checksums), encoding="ascii")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--incoming", type=Path, required=True)
    parser.add_argument("--out-dir", type=Path, required=True)
    parser.add_argument("--version", required=True)
    args = parser.parse_args()
    try:
        collect(args.incoming, args.out_dir, args.version)
    except (OSError, ValueError, tarfile.TarError) as error:
        parser.exit(1, f"error: {error}\n")


if __name__ == "__main__":
    main()
