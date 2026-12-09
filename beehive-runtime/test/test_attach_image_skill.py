from __future__ import annotations

import importlib.util
import tempfile
import unittest
from pathlib import Path
from unittest.mock import AsyncMock, Mock, patch

import rlm
from PIL import Image


SKILL = Path(__file__).parents[2] / "skills/attach-image/src/attach_image/attach_image.py"


class AttachImageSkillTest(unittest.IsolatedAsyncioTestCase):
    async def test_vision_validation_and_attachment(self) -> None:
        spec = importlib.util.spec_from_file_location("attach_image_audit", SKILL)
        assert spec and spec.loader
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "image.png"
            Image.new("RGB", (2, 2), "red").save(path)
            host = AsyncMock(return_value={"id": "model", "input": ["text", "image"]})
            emitted = Mock()
            with patch.object(rlm, "host_request", host), patch.object(rlm, "emit", emitted):
                result = await module.run(str(path))
                self.assertIn(str(path), result)
                attachment = emitted.call_args.args[0]["application/vnd.beehive.attachment+json"]
                self.assertEqual(attachment["mime_type"], "image/png")
                self.assertEqual(attachment["path"], str(path))
                host.return_value = {"id": "text-only", "input": ["text"]}
                emitted.reset_mock()
                with self.assertRaisesRegex(RuntimeError, "does not support vision"):
                    await module.run(str(path))
                emitted.assert_not_called()
