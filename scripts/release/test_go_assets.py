import hashlib
import io
import json
import os
import subprocess
import sys
import textwrap
import shutil
import tarfile
import tempfile
import unittest
from pathlib import Path

from scripts.release.go_assets import GO_TARGETS, collect


class ReleaseTagValidation(unittest.TestCase):
    def test_workflow_matches_go_packager_versions(self):
        root = Path(__file__).resolve().parents[2]
        workflow = (root / ".github/workflows/release.yml").read_text()
        step = workflow.split("      - name: Validate release tag\n        run: |\n", 1)[1].split("\n\n", 1)[0]
        script = textwrap.dedent(step)
        cases = {
            "v1.2.3": True, "v1.2.3-beta": True, "v1.2.3-beta.4": True,
            "1.2.3": False, "v1.2.3-beta+bad": False,
            "v1.2.3-beta_bad": False, "v1.2.3-rc1": False,
        }
        with tempfile.TemporaryDirectory() as directory:
            for tag, expected in cases.items():
                with self.subTest(tag=tag):
                    env = {**os.environ, "GITHUB_REF_TYPE": "tag", "GITHUB_REF_NAME": tag}
                    checked = subprocess.run(["bash", "-c", script], cwd=root, env=env, capture_output=True)
                    self.assertEqual(checked.returncode == 0, expected)
                    if tag.startswith("v"):
                        packed = subprocess.run(
                            [sys.executable, str(root / "scripts/package_release.py"),
                             "--go-binary", "--version", tag[1:], "--platform", "linux-x64",
                             "--binary", str(Path(directory) / "missing"), "--out-dir", directory],
                            capture_output=True, text=True,
                        )
                        self.assertEqual("binary not found" in packed.stderr, expected)


class GoAssetPromotion(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.incoming = Path(directory.name) / "incoming"
        self.output = Path(directory.name) / "release-out"
        self.version = "v1.2.3-beta.4"
        self.entries = []
        for platform, target in GO_TARGETS.items():
            folder = self.incoming / f"artifacts-{platform}"
            folder.mkdir(parents=True)
            binary = f"fixture for {target}".encode()
            name = f"beehive-1.2.3-beta.4-{platform}.tar.gz"
            with tarfile.open(folder / name, "w:gz") as tar:
                member = tarfile.TarInfo("beehive")
                member.mode, member.size = 0o755, len(binary)
                tar.addfile(member, io.BytesIO(binary))
            digest = hashlib.sha256((folder / name).read_bytes()).hexdigest()
            entry = {
                "version": self.version, "platform": platform, "target": target,
                "file": name, "sha256": digest,
                "executableSha256": hashlib.sha256(binary).hexdigest(),
            }
            (folder / f"{name}.sha256").write_text(f"{digest}  {name}\n")
            (folder / "binaries.json").write_text(json.dumps({"version": self.version, "binaries": [entry]}))
            self.entries.append(entry)

    def test_promotes_complete_matrix_without_changing_tag(self):
        collect(self.incoming, self.output, self.version)
        self.assertEqual(
            json.loads((self.output / "manifest.json").read_text()),
            {"version": self.version, "binaries": self.entries},
        )
        self.assertEqual(
            (self.output / "SHA256SUMS").read_text().splitlines(),
            [f"{e['sha256']}  {e['file']}" for e in self.entries],
        )

    def test_rejects_missing_platform_without_collecting_files(self):
        shutil.rmtree(self.incoming / "artifacts-linux-x64")
        with self.assertRaisesRegex(ValueError, "release matrix mismatch"):
            collect(self.incoming, self.output, self.version)
        self.assertFalse(self.output.exists())

    def test_rejects_inconsistent_platform_manifests(self):
        entry = self.entries[0]
        path = self.incoming / f"artifacts-{entry['platform']}" / "binaries.json"
        errors = {
            "target": "x86_64-unknown-linux-gnu",
            "version": "v1.2.2",
            "sha256": "0" * 64,
            "executableSha256": "0" * 64,
        }
        for key, invalid in errors.items():
            with self.subTest(key=key):
                path.write_text(json.dumps({"version": self.version, "binaries": [{**entry, key: invalid}]}))
                with self.assertRaisesRegex(ValueError, "does not match expected|checksum mismatch"):
                    collect(self.incoming, self.output, self.version)
                self.assertFalse(self.output.exists())
