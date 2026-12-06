#!/usr/bin/env python3
"""Run a Python tool through an extracted, native Go release binary."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile


TOOL_ID = "release-python"
EXPECTED = "PACKAGED-PYTHON-42\n"
FAUX_SCRIPT = {
    "responses": [
        {
            "content": [{
                "type": "toolCall",
                "id": TOOL_ID,
                "name": "python_repl",
                "arguments": {"code": 'print("PACKAGED-PYTHON-" + str(6 * 7))'},
            }],
            "stopReason": "toolUse",
        },
        "Packaged Python check complete.",
    ],
}


def verify(binary: Path) -> None:
    with tempfile.TemporaryDirectory(prefix="bh-release-kernel-") as directory:
        root = Path(directory)
        result = subprocess.run(
            [str(binary.resolve()), "--mode", "json", "--no-session", "Test packaged Python."],
            cwd=root,
            env={
                "PATH": os.environ["PATH"],
                "HOME": str(root),
                "TMPDIR": str(root),
                "XDG_CONFIG_HOME": str(root / "config"),
                "XDG_CACHE_HOME": str(root / "cache"),
                "XDG_DATA_HOME": str(root / "data"),
                "UV_CACHE_DIR": str(root / "uv-cache"),
                "UV_PYTHON_INSTALL_DIR": str(root / "uv-python"),
                "UV_SYSTEM_CERTS": "true",
                "BEEHIVE_CODING_AGENT_DIR": str(root / "agent"),
                "BEEHIVE_KERNEL_VENV": str(root / "kernel"),
                "DO_NOT_TRACK": "1",
                "BEEHIVE_OFFLINE": "1",
                "BEEHIVE_FAUX_SCRIPT": json.dumps(FAUX_SCRIPT),
            },
            capture_output=True,
            text=True,
        )
    messages = []
    for line in result.stdout.splitlines():
        if not line.startswith("{"):
            continue  # uv can print bootstrap progress to stdout before the JSON events.
        frame = json.loads(line)
        message = frame.get("message", {})
        if frame.get("type") == "message_end" and message.get("toolCallId") == TOOL_ID:
            messages.append(message)
    if result.returncode or len(messages) != 1 or not (
        messages[0].get("role") == "toolResult"
        and messages[0].get("toolName") == "python_repl"
        and messages[0].get("isError") is False
        and messages[0].get("content") == [{"type": "text", "text": EXPECTED}]
    ):
        raise SystemExit(
            f"Packaged Python check failed (exit {result.returncode}): {messages!r}\n"
            f"{result.stderr[-4000:]}"
        )
    print("Packaged Python check passed.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="path to the extracted Beehive executable")
    verify(parser.parse_args().binary)
