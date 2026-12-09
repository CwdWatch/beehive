from __future__ import annotations

import asyncio
import unittest
from unittest import mock

from rlm import repl


class HostRequestFailureTest(unittest.IsolatedAsyncioTestCase):
    async def test_broken_protocol_writer_fails_request_immediately(self) -> None:
        with mock.patch.object(repl, "_loop", asyncio.get_running_loop()), \
             mock.patch.object(repl, "_host_closed", False), \
             mock.patch.object(repl.os, "write", side_effect=BrokenPipeError("pipe closed")):
            with self.assertRaisesRegex(RuntimeError, "host request.*send"):
                await asyncio.wait_for(repl.host_request({"type": "demo"}), timeout=0.1)
        self.assertFalse(repl._pending_host)
