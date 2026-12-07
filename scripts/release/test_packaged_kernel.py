"""Tests for the isolated packaged-kernel verifier environment."""

from pathlib import Path
import tempfile
import unittest

from scripts.release.verify_packaged_kernel import isolated_environment


class PackagedKernelEnvironmentTest(unittest.TestCase):
    def test_cached_offline_bootstrap_is_opt_in(self):
        root = Path("/scratch/check")
        default = isolated_environment(root)
        self.assertEqual(default["UV_CACHE_DIR"], str(root / "uv-cache"))
        self.assertEqual(default["UV_PYTHON_INSTALL_DIR"], str(root / "uv-python"))
        self.assertNotIn("UV_OFFLINE", default)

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
