import json
import subprocess
import sys
from pathlib import Path

PLUGIN = """
from beehive_plugin import router_model

@router_model(id="r", name="R", context_window=1000)
def route(ctx):
    week = ctx.usage("anthropic")
    return "p/" + str(week.weekly_used_percent) if week else "p/none"
"""


def test_serve_lists_routes_and_asks_beehive_for_usage(tmp_path: Path):
    (tmp_path / "r.py").write_text(PLUGIN)
    host = subprocess.Popen(
        [sys.executable, "-m", "beehive_plugin.host", "serve", "--dir", str(tmp_path)],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
    )

    def send(message):
        host.stdin.write(json.dumps(message) + "\n")
        host.stdin.flush()

    def read():
        return json.loads(host.stdout.readline())

    send({"id": 1, "method": "list_models"})
    listing = read()["result"]
    assert [m["id"] for m in listing["models"]] == ["r"] and listing["errors"] == []

    params = {
        "model": "r",
        "session": {"active_id": "a", "session_id": "s", "cwd": "/", "name": None, "depth": 0, "is_subagent": False},
        "turn": {"estimated_input_tokens": 1, "has_images": False},
        "available": [],
    }
    send({"id": 2, "method": "route", "params": params})
    usage_request = read()
    assert usage_request["method"] == "usage" and usage_request["params"] == {"provider": "anthropic"}
    send({"id": usage_request["id"], "result": {
        "five_hour_used_percent": None, "weekly_used_percent": 42.0,
        "five_hour_resets_at": None, "weekly_resets_at": None}})
    assert read() == {"id": 2, "result": {"model": "p/42.0"}}
    host.stdin.close()
    host.wait(timeout=5)
