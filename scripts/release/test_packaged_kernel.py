"""Tests for the isolated packaged-kernel verifier environment."""

from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from scripts.release.verify_packaged_kernel import isolated_environment, verify


class PackagedKernelEnvironmentTest(unittest.TestCase):
    def test_verifier_starts_clean_and_does_not_inherit_installed_state(self):
        def run(command, *, cwd, env, **kwargs):
            root = Path(cwd)
            for name in ("UV_CACHE_DIR", "UV_PYTHON_INSTALL_DIR", "BEEHIVE_KERNEL_VENV",
                         "BEEHIVE_CODING_AGENT_DIR", "BEEHIVE_SOURCE_CHECKOUT"):
                path = Path(env[name])
                self.assertTrue(path.is_relative_to(root))
                self.assertFalse(path.exists())
            self.assertNotIn("BEEHIVE_PACKAGE_DIR", env)
            self.assertNotIn("BEEHIVE_KERNEL_PYTHON", env)
            self.assertFalse((root / "data/uv/python").exists())
            return unittest.mock.Mock(returncode=1, stdout="", stderr="")

        with patch.dict("os.environ", {"BEEHIVE_PACKAGE_DIR": "/installed",
                                       "BEEHIVE_KERNEL_PYTHON": "/installed/python"}):
            with patch("scripts.release.verify_packaged_kernel.subprocess.run", side_effect=run):
                with self.assertRaises(SystemExit):
                    verify(Path("/fake/beehive"))

    def test_arithmetic_only_result_does_not_verify_packaged_assets(self):
        import json
        result = unittest.mock.Mock(returncode=0, stderr="", stdout=json.dumps({
            "type": "message_end", "message": {"toolCallId": "release-python",
            "role": "toolResult", "toolName": "python_repl", "isError": False,
            "content": [{"type": "text", "text": "PACKAGED-PYTHON-42\n"}]}}))
        with patch("scripts.release.verify_packaged_kernel.subprocess.run", return_value=result):
            with self.assertRaises(SystemExit):
                verify(Path("/fake/beehive"))

    def test_packaged_asset_paths_are_checked_in_both_runtime_layouts(self):
        import json
        from scripts.release.verify_packaged_kernel import PROBE

        with tempfile.TemporaryDirectory() as directory:
            package = Path(directory) / "package"
            package.mkdir()
            binary = package / "beehive"
            skill = package / "skills/compact/src/compact/__init__.py"
            skill.parent.mkdir(parents=True)
            skill.touch()
            for layout in ("beehive-runtime", "dist/beehive-runtime"):
                runtime = package / layout
                (runtime / "src/rlm").mkdir(parents=True)
                (runtime / "pyproject.toml").write_text('[project]\nname = "beehive-runtime"\n')
                for name in ("__init__.py", "repl.py"):
                    (runtime / "src/rlm" / name).touch()
                actual = {"runtime": runtime.as_uri(), "skill": str(skill), "python_version": "3.14.2"}

                prefix_override = None

                def run(command, *, env, **kwargs):
                    actual["runtime_file"] = str(Path(env["BEEHIVE_KERNEL_VENV"]) / "lib/rlm/__init__.py")
                    actual["prefix"] = prefix_override or env["BEEHIVE_KERNEL_VENV"]
                    script = json.loads(env["BEEHIVE_FAUX_SCRIPT"])
                    self.assertEqual(script["responses"][0]["content"][0]["arguments"]["code"], PROBE)
                    message = {"toolCallId": "release-python", "role": "toolResult",
                               "toolName": "python_repl", "isError": False,
                               "content": [{"type": "text", "text": json.dumps(actual)}]}
                    return unittest.mock.Mock(returncode=0, stderr="", stdout=json.dumps(
                        {"type": "message_end", "message": message}))

                with self.subTest(layout=layout), patch(
                    "scripts.release.verify_packaged_kernel.subprocess.run", side_effect=run
                ):
                    output = StringIO()
                    with redirect_stdout(output):
                        verify(binary)
                    self.assertIn("Python 3.14.2", output.getvalue())
                    del actual["python_version"]
                    with self.assertRaises(SystemExit):
                        verify(binary)
                    actual["python_version"] = "3.14.2"
                    skill.unlink()
                    with self.assertRaises(SystemExit):
                        verify(binary)
                    skill.touch()
                    prefix_override = "/outside/kernel"
                    with self.assertRaises(SystemExit):
                        verify(binary)
                    prefix_override = None
                    for key in ("runtime", "skill"):
                        correct = actual[key]
                        actual[key] = "/outside/package"
                        with self.assertRaises(SystemExit):
                            verify(binary)
                        actual[key] = correct
                import shutil
                shutil.rmtree(runtime)

    def test_incomplete_primary_runtime_uses_valid_dist_runtime(self):
        import json

        with tempfile.TemporaryDirectory() as directory:
            package = Path(directory)
            (package / "beehive-runtime").mkdir()
            skill = package / "skills/compact/src/compact/__init__.py"
            skill.parent.mkdir(parents=True)
            skill.touch()
            runtime = package / "dist/beehive-runtime"
            (runtime / "src/rlm").mkdir(parents=True)
            (runtime / "pyproject.toml").write_text('[project]\nname = "beehive-runtime"\n')
            for name in ("__init__.py", "repl.py"):
                (runtime / "src/rlm" / name).touch()

            def run(command, *, env, **kwargs):
                actual = {"runtime": runtime.as_uri(),
                          "python_version": "3.14.2",
                          "prefix": env["BEEHIVE_KERNEL_VENV"],
                          "runtime_file": str(Path(env["BEEHIVE_KERNEL_VENV"]) / "lib/rlm/__init__.py"),
                          "skill": str(package / "skills/compact/src/compact/__init__.py")}
                message = {"toolCallId": "release-python", "role": "toolResult",
                           "toolName": "python_repl", "isError": False,
                           "content": [{"type": "text", "text": json.dumps(actual)}]}
                return unittest.mock.Mock(returncode=0, stderr="", stdout=json.dumps(
                    {"type": "message_end", "message": message}))

            with patch("scripts.release.verify_packaged_kernel.subprocess.run", side_effect=run):
                verify(package / "beehive")

    def test_bootstrap_failure_reports_stdout(self):
        with tempfile.TemporaryDirectory() as directory:
            package = Path(directory)
            binary = package / "beehive"
            binary.write_text('#!/bin/sh\nprintf "synthetic bootstrap failure on stdout\\n"\nexit 7\n')
            binary.chmod(0o755)
            runtime = package / "beehive-runtime"
            (runtime / "src/rlm").mkdir(parents=True)
            (runtime / "pyproject.toml").write_text('[project]\nname = "beehive-runtime"\n')
            for name in ("__init__.py", "repl.py"):
                (runtime / "src/rlm" / name).touch()
            skill = package / "skills/compact/src/compact/__init__.py"
            skill.parent.mkdir(parents=True)
            skill.touch()
            with self.assertRaises(SystemExit) as failure:
                verify(binary)
            self.assertIn("exit 7", str(failure.exception))
            self.assertIn("synthetic bootstrap failure on stdout", str(failure.exception))

    def test_cached_offline_bootstrap_is_opt_in(self):
        root = Path("/scratch/check")
        default = isolated_environment(root)
        self.assertEqual(default["UV_CACHE_DIR"], str(root / "uv-cache"))
        self.assertEqual(default["UV_PYTHON_INSTALL_DIR"], str(root / "uv-python"))
        self.assertNotIn("UV_OFFLINE", default)
        self.assertEqual(default["BEEHIVE_SOURCE_CHECKOUT"], str(root / "no-source-checkout"))

        with tempfile.TemporaryDirectory() as directory:
            scratch = Path(directory)
            cache, python, root = (scratch / name for name in ("cache", "python", "check"))
            cache.mkdir()
            python.mkdir()
            (cache / "package").write_text("cached")
            (python / "interpreter").write_text("managed")
            cached = isolated_environment(root, uv_cache_dir=cache,
                                          uv_python_install_dir=python, offline=True)
            self.assertEqual(cached["UV_CACHE_DIR"], str(root / "uv-cache"))
            self.assertEqual(cached["UV_OFFLINE"], "1")
            self.assertEqual(cached["BEEHIVE_KERNEL_VENV"], str(root / "kernel"))
            self.assertEqual((root / "uv-cache/package").read_text(), "cached")
            self.assertEqual((root / "data/uv/python/interpreter").read_text(), "managed")



if __name__ == "__main__":
    unittest.main()
