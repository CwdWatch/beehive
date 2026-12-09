from __future__ import annotations

import importlib.util
import unittest
from pathlib import Path
from unittest.mock import AsyncMock, patch


SKILLS = Path(__file__).parents[2] / "skills"


def load_skill(name: str):
    path = SKILLS / name / "src" / name.replace("-", "_") / "__init__.py"
    spec = importlib.util.spec_from_file_location("audit_" + name.replace("-", "_"), path)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class ControlSkillClientTest(unittest.IsolatedAsyncioTestCase):
    async def test_calls_route_arguments_and_surface_host_errors(self) -> None:
        cases = [
            ("goal", "get", (), {}, ("goal.get",)),
            ("goal", "get", (), {"session": "other"}, ("goal.control", {"op": "get", "session": "other"})),
            ("goal", "create", ("objective",), {"token_budget": 12}, ("goal.create", {"objective": "objective", "token_budget": 12})),
            ("goal", "complete", (), {}, ("goal.complete",)),
            ("goal", "pause", (), {"session": "other"}, ("goal.control", {"op": "pause", "session": "other"})),
            ("goal", "resume", (), {}, ("goal.control", {"op": "resume"})),
            ("goal", "stop", (), {}, ("goal.control", {"op": "stop"})),
            ("goal", "update", (), {"objective": "new", "token_budget": 3}, ("goal.control", {"op": "update", "objective": "new", "token_budget": 3})),
            ("compact", "status", (), {}, ("compact.status",)),
            ("compact", "run", ("focus",), {}, ("compact.run", {"instructions": "focus"})),
            ("refine", "status", (), {}, ("refine.status",)),
            ("refine", "run", ("focus",), {"group_": True}, ("refine.run", {"instructions": "focus", "group": True})),
            ("rlm-heartbeat", "list", (), {"include_inactive": True}, ("rlm_heartbeat.list", {"include_inactive": True})),
            ("rlm-heartbeat", "create", ("check",), {"interval": "every 5m", "delivery_mode": "follow_up"}, ("rlm_heartbeat.create", {"instruction": "check", "interval": "every 5m", "delivery_mode": "follow_up"})),
            ("rlm-heartbeat", "update", ("id",), {"status": "pause"}, ("rlm_heartbeat.update", {"id": "id", "status": "pause"})),
            ("rlm-heartbeat", "delete", ("id",), {}, ("rlm_heartbeat.delete", {"id": "id"})),
            ("agent-observe", "list_agents", (), {"include_descendants": True}, ("agent_observe.list", {"include_descendants": True})),
            ("agent-observe", "get_agent", ("child",), {}, ("agent_observe.get", {"target": "child"})),
            ("agent-observe", "recent_messages", ("child",), {"limit": 2, "max_chars": 100}, ("agent_observe.recent", {"target": "child", "limit": 2, "max_chars": 100})),
            ("agent-observe", "context_health", (), {"min_tool_percent": 10}, ("agent_observe.context_health", {"min_tool_percent": 10})),
        ]
        for skill, name, args, kwargs, expected in cases:
            with self.subTest(skill=skill, method=name, args=args, kwargs=kwargs):
                module = load_skill(skill)
                response = {"agents": []} if name == "context_health" else {"ok": True}
                host = AsyncMock(return_value=response)
                with patch.object(module, "host_request", host):
                    got = await getattr(module, name)(*args, **kwargs)
                    self.assertEqual(got, [] if name == "context_health" else response)
                    host.assert_awaited_once_with(*expected)
                    host.side_effect = RuntimeError("host failure")
                    with self.assertRaisesRegex(RuntimeError, "host failure"):
                        await getattr(module, name)(*args, **kwargs)
