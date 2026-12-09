from __future__ import annotations

import asyncio
import importlib.util
import tempfile
import unittest
from pathlib import Path


SKILL = Path(__file__).parents[2] / "skills/edit/src/edit/__init__.py"


class EditSkillTest(unittest.TestCase):
    def test_overlapping_matches_are_not_unique(self) -> None:
        spec = importlib.util.spec_from_file_location("edit_skill_overlap", SKILL)
        assert spec and spec.loader
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "file.txt"
            path.write_text("aaa")
            with self.assertRaises(ValueError):
                asyncio.run(module.run(str(path), "aa", "x"))
            self.assertEqual(path.read_text(), "aaa")

    def test_edit_preserves_unmodified_crlf_bytes(self) -> None:
        spec = importlib.util.spec_from_file_location("edit_skill_test", SKILL)
        assert spec and spec.loader
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "file.txt"
            path.write_bytes(b"first\r\nunique\r\nlast\r\n")
            asyncio.run(module.run(str(path), "unique", "changed"))
            self.assertEqual(path.read_bytes(), b"first\r\nchanged\r\nlast\r\n")
