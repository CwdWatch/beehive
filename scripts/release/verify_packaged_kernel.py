#!/usr/bin/env python3
"""Run a Python tool through an extracted, native Go release binary."""

import argparse
import json
import os
import re
import shutil
from pathlib import Path
import subprocess
import tempfile
import tomllib


TOOL_ID = "release-python"
PROBE = (
    "import json, importlib.metadata, sys, compact, rlm; "
    "print(json.dumps({'runtime': json.loads(importlib.metadata.distribution("
    "'beehive-runtime').read_text('direct_url.json'))['url'], "
    "'runtime_file': rlm.__file__, 'skill': compact.__file__, 'prefix': sys.prefix, "
    "'python_version': '.'.join(map(str, sys.version_info[:3]))}))"
)
FAUX_SCRIPT = {
    "responses": [
        {
            "content": [{
                "type": "toolCall",
                "id": TOOL_ID,
                "name": "python_repl",
                "arguments": {"code": PROBE},
            }],
            "stopReason": "toolUse",
        },
        "Packaged Python check complete.",
    ],
}


def isolated_environment(root: Path, *, uv_cache_dir: Path | None = None,
                         uv_python_install_dir: Path | None = None,
                         offline: bool = False) -> dict:
    if uv_cache_dir:
        shutil.copytree(uv_cache_dir, root / "uv-cache", symlinks=True)
    if uv_python_install_dir:
        # The bootstrap strips UV_PYTHON_INSTALL_DIR; seed uv's XDG default instead.
        shutil.copytree(uv_python_install_dir, root / "data/uv/python", symlinks=True)
    env = {
        "PATH": os.environ["PATH"],
        "HOME": str(root),
        "TMPDIR": str(root),
        "XDG_CONFIG_HOME": str(root / "config"),
        "XDG_CACHE_HOME": str(root / "cache"),
        "XDG_DATA_HOME": str(root / "data"),
        "UV_CACHE_DIR": str(root / "uv-cache"),
        "UV_PYTHON_INSTALL_DIR": str(root / "uv-python"),
        "UV_SYSTEM_CERTS": "true",
        # An untrimmed binary otherwise falls back to its build-time checkout.
        "BEEHIVE_SOURCE_CHECKOUT": str(root / "no-source-checkout"),
        "BEEHIVE_CODING_AGENT_DIR": str(root / "agent"),
        "BEEHIVE_KERNEL_VENV": str(root / "kernel"),
        "DO_NOT_TRACK": "1",
        "BEEHIVE_OFFLINE": "1",
    }
    if offline:
        env["UV_OFFLINE"] = "1"
    return env


def verify(binary: Path, *, uv_cache_dir: Path | None = None,
           uv_python_install_dir: Path | None = None, offline: bool = False) -> None:
    with tempfile.TemporaryDirectory(prefix="bh-release-kernel-") as directory:
        root = Path(directory)
        result = subprocess.run(
            [str(binary.resolve()), "--mode", "json", "--no-session", "Test packaged Python."],
            cwd=root,
            env={**isolated_environment(root, uv_cache_dir=uv_cache_dir,
                                        uv_python_install_dir=uv_python_install_dir, offline=offline),
                 "BEEHIVE_FAUX_SCRIPT": json.dumps(FAUX_SCRIPT)},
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
    package = binary.resolve().parent
    runtime = None
    for candidate in (package / "beehive-runtime", package / "dist/beehive-runtime"):
        try:
            with (candidate / "pyproject.toml").open("rb") as manifest:
                project = tomllib.load(manifest).get("project", {})
            if (isinstance(project, dict) and project.get("name") == "beehive-runtime"
                    and all((candidate / path).is_file() for path in
                            ("src/rlm/__init__.py", "src/rlm/repl.py"))):
                runtime = candidate
                break
        except (OSError, tomllib.TOMLDecodeError):
            continue
    if runtime is None:
        raise SystemExit("Packaged Python check failed: no valid packaged runtime source")
    skill = package / "skills/compact/src/compact/__init__.py"
    if not skill.is_file():
        raise SystemExit("Packaged Python check failed: no packaged compact skill")
    expected = {
        "runtime": runtime.resolve().as_uri(),
        "skill": str(skill.resolve()),
    }
    actual = None
    if len(messages) == 1:
        content = messages[0].get("content")
        if isinstance(content, list) and len(content) == 1 and content[0].get("type") == "text":
            try:
                actual = json.loads(content[0].get("text", ""))
            except (ValueError, TypeError):
                pass
    if result.returncode or len(messages) != 1 or not (
        messages[0].get("role") == "toolResult"
        and messages[0].get("toolName") == "python_repl"
        and messages[0].get("isError") is False
        and isinstance(actual, dict)
        and {key: actual.get(key) for key in expected} == expected
        and isinstance(actual.get("python_version"), str)
        and re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", actual["python_version"])
        and isinstance(actual.get("prefix"), str)
        and Path(actual["prefix"]).resolve() == (root / "kernel").resolve()
        and isinstance(actual.get("runtime_file"), str)
        and Path(actual["runtime_file"]).resolve().is_relative_to((root / "kernel").resolve())
    ):
        raise SystemExit(
            f"Packaged Python check failed (exit {result.returncode}): {messages!r}\n"
            f"stdout (last 4000 characters):\n{result.stdout[-4000:]}\n"
            f"stderr (last 4000 characters):\n{result.stderr[-4000:]}"
        )
    print(f"Packaged Python check passed (Python {actual['python_version']}).")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="path to the extracted Beehive executable")
    parser.add_argument("--uv-cache-dir", type=Path, help="explicit uv package cache for offline runs")
    parser.add_argument("--uv-python-install-dir", type=Path, help="explicit uv managed Python directory")
    parser.add_argument("--offline", action="store_true", help="disable uv network access")
    args = parser.parse_args()
    verify(args.binary, uv_cache_dir=args.uv_cache_dir,
           uv_python_install_dir=args.uv_python_install_dir, offline=args.offline)
