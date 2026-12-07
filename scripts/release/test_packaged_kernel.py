"""Tests for the isolated packaged-kernel verifier environment."""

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
