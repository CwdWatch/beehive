"""install-rust.sh seeds ~/.beehive/{workflows,plugins} from the payload without touching edits."""

import os
import platform
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
INSTALLER = ROOT / "install-rust.sh"
VERSION = "9.9.9"
PLATFORMS = {
    ("Linux", "x86_64"): "linux-x64",
    ("Linux", "aarch64"): "linux-arm64",
    ("Darwin", "arm64"): "darwin-arm64",
    ("Darwin", "x86_64"): "darwin-x64",
}


def make_archive(directory: Path, files: dict[str, str]) -> Path:
    """A release archive whose binary only answers --version and --beehive-bootstrap."""
    payload = directory / "payload"
    payload.mkdir()
    binary = payload / "beehive"
    binary.write_text(f"#!/bin/sh\n[ \"$1\" = --version ] && echo {VERSION}\nexit 0\n")
    binary.chmod(0o755)
    for name, content in files.items():
        (payload / name).parent.mkdir(parents=True, exist_ok=True)
        (payload / name).write_text(content)
    archive = directory / f"beehive-{VERSION}-{PLATFORMS[(platform.system(), platform.machine())]}.tar.gz"
    with tarfile.open(archive, "w:gz") as tar:
        for entry in sorted(payload.rglob("*")):
            tar.add(entry, arcname=str(entry.relative_to(payload)), recursive=False)
    return archive


class InstallSeed(unittest.TestCase):
    def install(self, home: Path, archive: Path) -> None:
        env = {
            "HOME": str(home),
            "PATH": os.environ["PATH"],
            "BEEHIVE_RUST_PREFIX": str(home / "prefix"),
        }
        result = subprocess.run(
            ["sh", str(INSTALLER), "--archive", str(archive), "--no-daemon"],
            env=env, capture_output=True, text=True, timeout=120,
        )
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_validated_go_archive_installs_dependency_notices(self) -> None:
        root = ROOT
        sys.path.insert(0, str(root / "scripts"))
        from package_release import stage, write_tar
        from release.go_assets import GO_LICENSE_FILES, verify_payload

        with tempfile.TemporaryDirectory(prefix="install-notices-") as tmp:
            base = Path(tmp)
            home = base / "home"
            home.mkdir()
            source = base / "main.go"
            source.write_text('package main\nimport ("fmt"; "os")\nfunc main() { if len(os.Args) > 1 && os.Args[1] == "--version" { fmt.Println("9.9.9") } }\n')
            binary = base / "binary"
            subprocess.run(["go", "build", "-o", str(binary), str(source)],
                           check=True, cwd=root, env={**os.environ, "GOFLAGS": "-mod=mod"})
            catalogs = base / "catalogs"
            catalogs.mkdir()
            for name in ("models.bundled.json", "mcp-services.bundled.json"):
                (catalogs / name).write_text("{}")
            staged = base / "staged"
            stage(root, binary, VERSION, staged, catalogs, "beehive", build="Go")
            target = PLATFORMS[(platform.system(), platform.machine())]
            archive = base / f"beehive-{VERSION}-{target}.tar.gz"
            write_tar(staged, archive)
            verify_payload(archive, VERSION, target)
            self.install(home, archive)
            installed = home / "prefix" / "share" / "beehive"
            for name in GO_LICENSE_FILES:
                self.assertEqual((installed / name).read_bytes(), (root / name).read_bytes())

    def test_installs_create_update_untouched_and_keep_edited_files(self) -> None:
        with tempfile.TemporaryDirectory(prefix="install-seed-") as tmp:
            home = Path(tmp) / "home"
            home.mkdir()
            plugins = home / ".beehive" / "plugins"
            first = make_archive(Path(tmp), {"plugins/a.py": "A=1\n", "plugins/b.py": "B=1\n", "workflows/w.json": "{}\n"})
            self.install(home, first)
            self.assertEqual((plugins / "a.py").read_text(), "A=1\n")
            self.assertEqual((home / ".beehive" / "workflows" / "w.json").read_text(), "{}\n")

            (plugins / "b.py").write_text("B=edited\n")
            (Path(tmp) / "payload").rename(Path(tmp) / "payload-1")
            first.unlink()
            second = make_archive(Path(tmp), {"plugins/a.py": "A=2\n", "plugins/b.py": "B=2\n", "workflows/w.json": "{}\n"})
            self.install(home, second)
            self.assertEqual((plugins / "a.py").read_text(), "A=2\n", "an untouched file is updated")
            self.assertEqual((plugins / "b.py").read_text(), "B=edited\n", "an edited file is kept")


if __name__ == "__main__":
    unittest.main()
