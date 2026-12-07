import hashlib
import io
import json
import os
import subprocess
import sys
import textwrap
import shutil
import struct
import tarfile
import tempfile
import unittest
from pathlib import Path

from scripts.release.go_assets import GO_LICENSE_FILES, GO_TARGETS, collect


class NativeReleaseRunner(unittest.TestCase):
    def test_runner_matches_release_platform(self):
        from scripts.release.verify_native_platform import matches

        runners = {
            "linux-x64": ("Linux", "x86_64"),
            "linux-arm64": ("Linux", "aarch64"),
            "darwin-x64": ("Darwin", "x86_64"),
            "darwin-arm64": ("Darwin", "arm64"),
        }
        self.assertEqual(set(runners), set(GO_TARGETS))
        for alias in runners:
            for actual_alias, (system, machine) in runners.items():
                with self.subTest(alias=alias, actual=actual_alias):
                    self.assertEqual(matches(alias, system, machine), alias == actual_alias)
        self.assertFalse(matches("linux-x64", "Linux", "unknown"))
        self.assertFalse(matches("unknown", "Linux", "x86_64"))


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
                    env = {**os.environ, "GITHUB_EVENT_NAME": "push", "GITHUB_REF_TYPE": "tag",
                           "GITHUB_REF_NAME": tag, "RELEASE_VERSION": tag}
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


class ReleaseRehearsal(unittest.TestCase):
    def test_manual_run_verifies_without_publishing(self):
        root = Path(__file__).resolve().parents[2]
        workflow = (root / ".github/workflows/release.yml").read_text()
        self.assertIn("  workflow_dispatch:\n", workflow)
        self.assertIn("${{ github.event_name == 'workflow_dispatch' && inputs.version || github.ref_name }}", workflow)
        before_promote, promote = workflow.split("  promote:\n", 1)
        self.assertIn("if: github.event_name == 'push' && github.ref_type == 'tag'", promote)
        self.assertNotIn(": write", before_promote)
        verify = workflow.split("  verify-native:\n", 1)[1].split("\n  promote:\n", 1)[0]
        self.assertIn("github.event_name == 'workflow_dispatch'", verify)
        step = workflow.split("      - name: Validate release tag\n        run: |\n", 1)[1].split("\n\n", 1)[0]
        for version, expected in [("v1.2.3", True), ("v1.2.3-beta.1", True),
                                  ("main", False), ("v1.2.3; touch pwned", False)]:
            with self.subTest(version=version):
                env = {**os.environ, "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_REF_TYPE": "branch",
                       "GITHUB_REF_NAME": "main", "RELEASE_VERSION": version}
                checked = subprocess.run(["bash", "-c", textwrap.dedent(step)], cwd=root, env=env, capture_output=True)
                self.assertEqual(checked.returncode == 0, expected)


def fixture_binary(target):
    # Sufficient headers for inspecting the target without running the fixture.
    arm = target.startswith("aarch64-")
    if target.endswith("-darwin"):
        cpu = 0x0100000C if arm else 0x01000007
        return struct.pack("<8I", 0xFEEDFACF, cpu, 0, 2, 0, 0, 0, 0)
    machine = 183 if arm else 62
    identity = b"\x7fELF\x02\x01\x01" + bytes(9)
    return (identity + struct.pack("<HHI", 2, machine, 1)).ljust(64, b"\0")


class GoDependencyLicenses(unittest.TestCase):
    def test_homebrew_candidate_installs_dependency_notices(self):
        import re

        root = Path(__file__).resolve().parents[2]
        sys.path.insert(0, str(root / "scripts/release"))
        from assemble_source import REQUIRED_TREE_ENTRIES, check_required_tree

        formula = (root / "packaging/homebrew/Formula/beehive.rb").read_text()
        installs = re.findall(r'^\s*libexec\.install ([^\n]+)', formula, re.MULTILINE)
        with tempfile.TemporaryDirectory() as directory:
            staged = Path(directory)
            for entry in REQUIRED_TREE_ENTRIES:
                path = staged / entry
                if "." in path.name:
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.touch()
                else:
                    path.mkdir(parents=True, exist_ok=True)
            for entry in ("LICENSE", "beehive-runtime/pyproject.toml",
                          "beehive-runtime/src/rlm/__init__.py",
                          "beehive-runtime/src/rlm/repl.py"):
                path = staged / entry
                path.parent.mkdir(parents=True, exist_ok=True)
                path.touch()
            for line in installs:
                for name in re.findall(r'"([^"]+)"', line):
                    if name == "licenses":
                        shutil.copytree(root / name, staged / name)
            check_required_tree(staged)
            for name in GO_LICENSE_FILES:
                self.assertEqual((staged / name).read_bytes(), (root / name).read_bytes())

    def test_go_package_includes_dependency_licenses_and_notices(self):
        root = Path(__file__).resolve().parents[2]
        sys.path.insert(0, str(root / "scripts"))
        from package_release import stage, write_tar
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            binary = base / "binary"
            binary.write_bytes(b"binary")
            catalogs = base / "catalogs"
            catalogs.mkdir()
            for name in ("models.bundled.json", "mcp-services.bundled.json"):
                (catalogs / name).write_text("{}")
            staged = base / "staged"
            stage(root, binary, "1.2.3", staged, catalogs, "beehive", build="Go")
            archive = base / "release.tar.gz"
            write_tar(staged, archive)
            with tarfile.open(archive) as tar:
                for path in GO_LICENSE_FILES:
                    self.assertEqual(tar.extractfile(path).read(), (root / path).read_bytes())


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
            binary = fixture_binary(target)
            name = f"beehive-1.2.3-beta.4-{platform}.tar.gz"
            digest = self.write_archive(folder / name, binary)
            entry = {
                "version": self.version, "platform": platform, "target": target,
                "file": name, "sha256": digest,
                "executableSha256": hashlib.sha256(binary).hexdigest(),
            }
            (folder / f"{name}.sha256").write_text(f"{digest}  {name}\n")
            (folder / "binaries.json").write_text(json.dumps({"version": self.version, "binaries": [entry]}))
            self.entries.append(entry)

    def write_archive(self, archive, binary, *, include_runtime=True, version=None,
                      model_catalog=b"{}", mcp_catalog=b"{}", omit_module=None, omit_license=None):
        with tarfile.open(archive, "w:gz") as tar:
            for folder in ("beehive-runtime", "beehive-runtime/src", "beehive-runtime/src/rlm",
                           "skills", "workflows", "plugins"):
                member = tarfile.TarInfo(folder)
                member.type = tarfile.DIRTYPE
                tar.addfile(member)
            files = {
                "beehive": binary,
                "package.json": json.dumps({"version": version or self.version[1:], "bin": {"beehive": "beehive"}}).encode(),
                "LICENSE": b"fixture",
                "licenses/golang.org/x/net/LICENSE": b"license",
                "licenses/golang.org/x/net/PATENTS": b"patents",
                "README.md": b"fixture",
                "models.bundled.json": model_catalog,
                "mcp-services.bundled.json": mcp_catalog,
                "beehive-runtime/pyproject.toml": b"[project]",
                "beehive-runtime/src/rlm/__init__.py": b"# fixture package",
                "beehive-runtime/src/rlm/bash.py": b"# fixture bash",
                "beehive-runtime/src/rlm/factory.py": b"# fixture factory",
                "beehive-runtime/src/rlm/harness.py": b"# fixture harness",
            }
            from scripts.release.go_assets import GO_LICENSE_FILES
            for path in GO_LICENSE_FILES:
                files.setdefault(path, b"notice")
            if omit_module:
                del files[f"beehive-runtime/src/rlm/{omit_module}.py"]
            if omit_license:
                del files[omit_license]
            if include_runtime:
                files["beehive-runtime/src/rlm/repl.py"] = b"# fixture runtime"
            for name, data in files.items():
                member = tarfile.TarInfo(name)
                member.mode, member.size = (0o755 if name == "beehive" else 0o644), len(data)
                tar.addfile(member, io.BytesIO(data))
        return hashlib.sha256(archive.read_bytes()).hexdigest()

    def test_rejects_invalid_payload_even_with_matching_checksums(self):
        entry = self.entries[0]
        folder = self.incoming / f"artifacts-{entry['platform']}"
        name = entry["file"]
        binary = fixture_binary(entry["target"])
        cases = [({"include_runtime": False}, "missing release file.*repl.py"),
                 ({"version": "1.2.2"}, "package.json does not match"),
                 ({"omit_module": "__init__"}, "missing release file.*__init__.py"),
                 ({"omit_module": "bash"}, "missing release file.*bash.py"),
                 ({"omit_module": "factory"}, "missing release file.*factory.py"),
                 ({"omit_module": "harness"}, "missing release file.*harness.py"),
                 ({"omit_license": "licenses/golang.org/x/net/LICENSE"}, "missing release file.*licenses/golang.org/x/net/LICENSE")]
        for sequence, (changes, message) in enumerate(cases):
            with self.subTest(changes=changes):
                output = self.output.with_name(f"invalid-{sequence}")
                digest = self.write_archive(folder / name, binary, **changes)
                (folder / f"{name}.sha256").write_text(f"{digest}  {name}\n")
                (folder / "binaries.json").write_text(json.dumps({"version": self.version, "binaries": [{**entry, "sha256": digest}]}))
                with self.assertRaisesRegex(ValueError, message):
                    collect(self.incoming, output, self.version)
                self.assertFalse(output.exists())

    def test_rejects_each_missing_dependency_notice(self):
        from scripts.release.go_assets import verify_payload

        entry = self.entries[0]
        archive = self.incoming / f"artifacts-{entry['platform']}" / entry["file"]
        binary = fixture_binary(entry["target"])
        for notice in GO_LICENSE_FILES:
            with self.subTest(notice=notice):
                self.write_archive(archive, binary, omit_license=notice)
                with self.assertRaisesRegex(ValueError, "missing release file") as error:
                    verify_payload(archive, self.version[1:], entry["platform"])
                self.assertIn(notice, str(error.exception))

    def test_rejects_duplicate_non_required_member_with_matching_checksums(self):
        entry = self.entries[0]
        folder = self.incoming / f"artifacts-{entry['platform']}"
        name = entry["file"]
        archive = folder / name
        with tarfile.open(archive, "r:gz") as source:
            members = [(member, source.extractfile(member).read() if member.isfile() else None)
                       for member in source]
        with tarfile.open(archive, "w:gz") as output:
            for member, data in members:
                output.addfile(member, io.BytesIO(data) if data is not None else None)
            for data in (b"first", b"second"):
                member = tarfile.TarInfo("plugins/example.py")
                member.size = len(data)
                output.addfile(member, io.BytesIO(data))
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        (folder / f"{name}.sha256").write_text(f"{digest}  {name}\n")
        (folder / "binaries.json").write_text(json.dumps({
            "version": self.version, "binaries": [{**entry, "sha256": digest}],
        }))
        with self.assertRaisesRegex(ValueError, "duplicate release member plugins/example.py"):
            collect(self.incoming, self.output, self.version)
        self.assertFalse(self.output.exists())

    def test_rejects_different_catalog_on_one_platform(self):
        entry = self.entries[-1]
        folder = self.incoming / f"artifacts-{entry['platform']}"
        name = entry["file"]
        binary = fixture_binary(entry["target"])
        for catalog, field in (("models", "model_catalog"), ("mcp-services", "mcp_catalog")):
            with self.subTest(catalog=catalog):
                digest = self.write_archive(folder / name, binary, **{field: b'{"changed": true}'})
                (folder / f"{name}.sha256").write_text(f"{digest}  {name}\n")
                (folder / "binaries.json").write_text(json.dumps({"version": self.version, "binaries": [{**entry, "sha256": digest}]}))
                with self.assertRaisesRegex(ValueError, rf"{entry['platform']}: {catalog}\.bundled\.json differs"):
                    collect(self.incoming, self.output, self.version)
                self.assertFalse(self.output.exists())

    def test_rejects_inconsistent_archive_sidecar(self):
        entry = self.entries[0]
        folder = self.incoming / f"artifacts-{entry['platform']}"
        sidecar = folder / f"{entry['file']}.sha256"
        sidecar.write_text(f"{'0' * 64}  {entry['file']}\n")
        with self.assertRaisesRegex(ValueError, "archive checksum mismatch"):
            collect(self.incoming, self.output, self.version)
        self.assertFalse(self.output.exists())

    def test_rejects_wrong_executable_target_even_with_matching_checksums(self):
        entry = self.entries[0]
        folder = self.incoming / f"artifacts-{entry['platform']}"
        name = entry["file"]
        for wrong in ("x86_64-apple-darwin", "aarch64-unknown-linux-gnu"):
            with self.subTest(wrong=wrong):
                output = self.output.with_name(wrong)
                binary = fixture_binary(wrong)
                digest = self.write_archive(folder / name, binary)
                manifest_entry = {**entry, "sha256": digest,
                                  "executableSha256": hashlib.sha256(binary).hexdigest()}
                (folder / f"{name}.sha256").write_text(f"{digest}  {name}\n")
                (folder / "binaries.json").write_text(json.dumps({"version": self.version, "binaries": [manifest_entry]}))
                with self.assertRaisesRegex(ValueError, "executable does not match darwin-arm64"):
                    collect(self.incoming, output, self.version)
                self.assertFalse(output.exists())

    def test_each_platform_rejects_every_other_executable_target(self):
        from scripts.release.go_assets import verify_payload

        for entry in self.entries:
            archive = self.incoming / f"artifacts-{entry['platform']}" / entry["file"]
            for other_platform, other_target in GO_TARGETS.items():
                if other_platform == entry["platform"]:
                    continue
                with self.subTest(platform=entry["platform"], executable=other_platform):
                    self.write_archive(archive, fixture_binary(other_target))
                    with self.assertRaisesRegex(ValueError, f"executable does not match {entry['platform']}"):
                        verify_payload(archive, self.version[1:], entry["platform"])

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


class SourceTreeInputs(unittest.TestCase):
    def test_source_archive_excludes_rust_inputs_and_is_deterministic(self):
        release_dir = Path(__file__).resolve().parent
        sys.path.insert(0, str(release_dir))
        try:
            from assemble_source import export_tree, pack_source_tarball
        finally:
            sys.path.pop(0)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            repo = root / "repo"
            repo.mkdir()
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            files = {
                "go.mod": "module example\n",
                "cmd/beehive/main.go": "package main\n",
                ".cargo/config.toml": "rust config\n",
                "Cargo.toml": "rust workspace\n",
                "Cargo.lock": "rust lock\n",
                "crates/example/src/lib.rs": "rust code\n",
                "deny.toml": "rust policy\n",
                "vendor/example/lib.rs": "rust vendor\n",
            }
            for name, contents in files.items():
                path = repo / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(contents)
            subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
            subprocess.run(["git", "-C", str(repo), "-c", "user.name=Test", "-c",
                            "user.email=test@example.invalid", "commit", "-qm", "fixture"], check=True)
            (repo / "go.mod").write_text("uncommitted change\n")
            archives = []
            for index in range(2):
                staging = root / f"stage-{index}"
                staging.mkdir()
                export_tree(repo, staging)
                archive = root / f"source-{index}.tar.gz"
                pack_source_tarball(staging, archive)
                archives.append(archive.read_bytes())
            self.assertEqual(archives[0], archives[1])
            with tarfile.open(fileobj=io.BytesIO(archives[0]), mode="r:gz") as archive:
                self.assertEqual(archive.getnames(), ["cmd", "cmd/beehive", "cmd/beehive/main.go", "go.mod"])
                self.assertEqual(archive.extractfile("go.mod").read(), b"module example\n")

    def test_go_source_tree_does_not_require_rust_workspace(self):
        release_dir = Path(__file__).resolve().parent
        sys.path.insert(0, str(release_dir))
        try:
            from assemble_source import GO_LICENSE_FILES, check_required_tree
        finally:
            sys.path.pop(0)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ("cmd", "internal", "catalog", "beehive-runtime",
                         "skills", "workflows", "plugins"):
                (root / name).mkdir()
            for name in ("go.mod", "go.sum", "catalog_embed.go",
                         "changelog_embed.go", "CHANGELOG.md", "LICENSE", "README.md",
                         "catalog/models.json", "catalog/mcp-services.json", "catalog/model_prompts.json",
                         "beehive-runtime/pyproject.toml", "beehive-runtime/src/rlm/__init__.py",
                         "beehive-runtime/src/rlm/repl.py"):
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.touch()
            for name in GO_LICENSE_FILES:
                notice = root / name
                notice.parent.mkdir(parents=True, exist_ok=True)
                notice.touch()
            check_required_tree(root)
            for name in ("beehive-runtime/pyproject.toml", "beehive-runtime/src/rlm/__init__.py"):
                with self.subTest(missing=name):
                    path = root / name
                    path.unlink()
                    with self.assertRaises(SystemExit):
                        check_required_tree(root)
                    path.touch()
            (root / "LICENSE").unlink()
            (root / "LICENSE").mkdir()
            with self.assertRaises(SystemExit):
                check_required_tree(root)
            (root / "LICENSE").rmdir()
            (root / "LICENSE").touch()
            (root / "go.mod").unlink()
            with self.assertRaises(SystemExit):
                check_required_tree(root)
