#!/usr/bin/env python3
"""Exercise the source assembler against a committed Go/Rust fixture tree."""

import contextlib
import hashlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest

RELEASE = Path(__file__).resolve().parent


class SourceArchiveTest(unittest.TestCase):
    def test_assembler_exports_committed_go_tree_without_rust(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo, catalogs = root / "repo", root / "catalogs"
            repo.mkdir()
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            runtime_files = (
                "beehive-runtime/pyproject.toml",
                *(f"beehive-runtime/src/rlm/{name}.py" for name in ("__init__", "repl", "bash", "factory", "harness")),
            )
            # Each required directory needs a committed file, not just an empty directory.
            for name in ("go.mod", "go.sum", "catalog_embed.go", "changelog_embed.go",
                         "CHANGELOG.md", "LICENSE", "README.md", "cmd/main.go",
                         "internal/code.go", "catalog/models.json", *runtime_files,
                         "skills/skill.md", "workflows/workflow.md", "plugins/plugin.py",
                         ".cargo/config.toml", "Cargo.toml", "Cargo.lock", "crates/lib.rs",
                         "deny.toml", "vendor/library.rs"):
                path = repo / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(f"committed {name}\n")
            subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
            subprocess.run(["git", "-C", str(repo), "-c", "user.name=Fixture",
                            "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture"],
                           check=True)
            subprocess.run([sys.executable, str(RELEASE / "bundle_catalog.py"), "generate",
                            "--fixture", "--out", str(catalogs)], check=True, capture_output=True)
            missing = subprocess.run([sys.executable, str(RELEASE / "assemble_source.py"),
                                      "--repo-root", str(repo), "--version", "1.2.3",
                                      "--out-dir", str(root / "missing"), "--catalog-assets", str(catalogs)],
                                     capture_output=True, text=True)
            self.assertNotEqual(missing.returncode, 0)
            self.assertIn("catalog/mcp-services.json", missing.stderr)
            self.assertIn("catalog/model_prompts.json", missing.stderr)
            self.assertIn("licenses/golang.org/x/net/LICENSE", missing.stderr)
            self.assertIn("licenses/golang.org/x/net/PATENTS", missing.stderr)
            sys.path.insert(0, str(RELEASE))
            from assemble_source import check_required_tree, export_tree
            project = RELEASE.parents[1]
            notices = sorted(str(path.relative_to(project)) for path in (project / "licenses").rglob("*")
                             if path.is_file())
            self.assertTrue(notices)
            for name in ("catalog/mcp-services.json", "catalog/model_prompts.json", *notices):
                path = repo / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(f"committed {Path(name).name}\n")
            subprocess.run(["git", "-C", str(repo), "add", "catalog", "licenses"], check=True)
            subprocess.run(["git", "-C", str(repo), "-c", "user.name=Fixture",
                            "-c", "user.email=fixture@example.invalid", "commit", "-qm", "notices"],
                           check=True)
            staging = root / "staging"
            staging.mkdir()
            export_tree(repo, staging)
            for name in notices:
                with self.subTest(missing_notice=name):
                    path = staging / name
                    data = path.read_bytes()
                    path.unlink()
                    try:
                        with contextlib.redirect_stderr(io.StringIO()) as error:
                            with self.assertRaises(SystemExit):
                                check_required_tree(staging)
                        self.assertIn(name, error.getvalue())
                    finally:
                        path.write_bytes(data)
            (repo / "go.mod").write_text("dirty change\n")
            archives = []
            for out in (root / "one", root / "two"):
                subprocess.run([sys.executable, str(RELEASE / "assemble_source.py"),
                                "--repo-root", str(repo), "--version", "1.2.3",
                                "--out-dir", str(out), "--catalog-assets", str(catalogs)],
                               check=True, capture_output=True)
                archive = out / "beehive-1.2.3-src.tar.gz"
                archives.append(archive.read_bytes())
                self.assertEqual((out / "SHA256SUMS").read_text(),
                                 f"{hashlib.sha256(archives[-1]).hexdigest()}  {archive.name}\n")
                self.assertEqual(json.loads((out / "manifest.json").read_text()),
                                 {"version": "v1.2.3", "binaries": []})
                with tarfile.open(archive) as tar:
                    names = set(tar.getnames())
                    for name in runtime_files:
                        self.assertEqual(tar.extractfile(name).read(), f"committed {name}\n".encode(), name)
                    self.assertTrue({"go.mod", "cmd/main.go", "internal/code.go", "catalog/models.json",
                                     "catalog/mcp-services.json", "catalog/model_prompts.json"} <= names)
                    self.assertFalse({".cargo", "Cargo.toml", "Cargo.lock", "crates", "deny.toml", "vendor"} & names)
                    self.assertEqual(tar.extractfile("go.mod").read(), b"committed go.mod\n")
                    for name in notices:
                        self.assertEqual(tar.extractfile(name).read(),
                                         f"committed {Path(name).name}\n".encode())
                    for name in ("models.bundled.json", "mcp-services.bundled.json"):
                        self.assertEqual(tar.extractfile(name).read(), (catalogs / name).read_bytes())
            self.assertEqual(archives[0], archives[1])

            subprocess.run(["git", "-C", str(repo), "rm", "-q",
                            "beehive-runtime/src/rlm/repl.py"], check=True)
            subprocess.run(["git", "-C", str(repo), "-c", "user.name=Fixture",
                            "-c", "user.email=fixture@example.invalid", "commit", "-qm", "missing repl"],
                           check=True)
            missing_repl = subprocess.run(
                [sys.executable, str(RELEASE / "assemble_source.py"),
                 "--repo-root", str(repo), "--version", "1.2.3",
                 "--out-dir", str(root / "missing-repl"), "--catalog-assets", str(catalogs)],
                capture_output=True, text=True)
            self.assertNotEqual(missing_repl.returncode, 0)
            self.assertIn("beehive-runtime/src/rlm/repl.py", missing_repl.stderr)


if __name__ == "__main__":
    unittest.main()
