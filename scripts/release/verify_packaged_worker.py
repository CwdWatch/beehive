#!/usr/bin/env python3
"""Verify an extracted native release can start, route to, and reap a session worker."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time

from verify_packaged_kernel import isolated_environment


REPLY = "Response from the packaged session worker."


def connect(path, daemon):
    deadline = time.monotonic() + 20
    conn = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    conn.settimeout(30)
    while time.monotonic() < deadline and daemon.poll() is None:
        try:
            conn.connect(str(path))
            return conn
        except (FileNotFoundError, ConnectionRefusedError):
            time.sleep(0.05)
        except BaseException:
            conn.close()
            raise
    conn.close()
    raise RuntimeError(f"daemon did not accept a connection (exit {daemon.poll()})")


def request(conn, frames, protocol, request_id, command, *, expected_error_info=None):
    envelope = {"type": "command", "id": request_id, "protocol": protocol, "command": command}
    conn.sendall((json.dumps(envelope) + "\n").encode())
    for line in frames:
        frame = json.loads(line)
        if frame.get("type") != "response" or frame.get("id") != request_id:
            continue
        if expected_error_info is not None:
            if frame.get("success") is not False or frame.get("errorInfo") != expected_error_info:
                raise RuntimeError(f"unexpected {command['type']} refusal: {frame!r}")
            return None
        if not frame.get("success"):
            raise RuntimeError(f"{command['type']} failed: {frame.get('error')}")
        return frame.get("data")
    raise RuntimeError(f"connection closed before the {command['type']} reply")


def verify(binary: Path):
    with tempfile.TemporaryDirectory(prefix="bhw-") as directory:
        root = Path(directory)
        endpoint = root / "d.sock"
        script = root / "script.json"
        script.write_text(json.dumps({"engine": "faux", "responses": [REPLY]}))
        agent = root / "agent"
        agent.mkdir()
        (agent / "settings.json").write_text('{"webServer":{"enabled":false}}')
        held = root.resolve() / "held.jsonl"
        timestamp = "2026-01-01T00:00:00Z"
        held.write_text(json.dumps({
            "type": "session", "version": 3, "id": "held", "cwd": str(root), "timestamp": timestamp,
        }) + "\n")
        digest = hashlib.sha256(os.fsencode(held)).hexdigest()
        lease = agent / "session-leases" / f"{digest}.lock"
        lease.mkdir(parents=True)
        # This process stays alive through create, but the supervisor has no resident for it.
        (lease / "owner.json").write_text(json.dumps({
            "version": 1, "token": "packaged-verifier", "pid": os.getpid(),
            "sessionPath": str(held), "activeSessionId": "held-active", "createdAt": timestamp,
        }))
        with (root / "daemon.log").open("w+") as log:
            daemon = subprocess.Popen(
                [str(binary.resolve()), "--mode", "daemon", "--daemon-socket", str(endpoint)],
                cwd=root, env=isolated_environment(root), stdin=subprocess.DEVNULL,
                stdout=log, stderr=subprocess.STDOUT,
            )
            try:
                with connect(endpoint, daemon) as conn, conn.makefile("rb") as frames:
                    hello = json.loads(frames.readline())
                    if hello.get("type") != "daemon_hello" or hello.get("supervisorPid") != daemon.pid:
                        raise RuntimeError("hello did not identify the launched supervisor")

                    def call(kind, **fields):
                        return request(conn, frames, hello["protocol"], kind, {"type": kind, **fields})

                    request(conn, frames, hello["protocol"], "held-create", {
                        "type": "create", "sessionPath": str(held), "config": {"cwd": str(root)},
                    }, expected_error_info={
                        "code": "session_already_active", "sessionPath": str(held), "activeSessionId": "held-active",
                    })
                    created = call("create", config={"cwd": str(root), "script": str(script)})
                    active = created["activeSessionId"]
                    state = call("get_state", activeSessionId=active)
                    worker = state.get("workerPid")
                    if type(worker) is not int or worker <= 1 or worker == daemon.pid:
                        raise RuntimeError(f"expected a distinct session worker PID, got {worker}")
                    os.kill(worker, 0)
                    call("prompt_and_wait", activeSessionId=active, message="Test packaged worker.")
                    reply = call("get_last_assistant_text", activeSessionId=active)
                    if reply != {"text": REPLY}:
                        raise RuntimeError(f"unexpected worker reply: {reply!r}")
                    call("shutdown")
                if daemon.wait(timeout=30) != 0:
                    raise RuntimeError(f"daemon shutdown exited {daemon.returncode}")
                try:
                    os.kill(worker, 0)
                except ProcessLookupError:
                    pass
                else:
                    raise RuntimeError(f"session worker PID {worker} still exists after shutdown")
            except (OSError, ValueError, KeyError, RuntimeError, subprocess.SubprocessError) as error:
                log.seek(0)
                raise SystemExit(f"Packaged worker check failed: {error}\n{log.read()[-4000:]}") from error
            finally:
                if daemon.poll() is None:
                    daemon.terminate()
                    try:
                        daemon.wait(timeout=30)
                    except subprocess.TimeoutExpired:
                        daemon.kill()
                        daemon.wait()
    print("Packaged session worker check passed.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="path to the extracted Beehive executable")
    verify(parser.parse_args().binary)
