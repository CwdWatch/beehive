from __future__ import annotations

import asyncio
import io
import json
import os
import resource
import shlex
import signal
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from pathlib import Path
from unittest import mock

from rlm import bash

# The package re-exports the bash() function under the same name, so reach the
# module through sys.modules for internals.
bash_module = sys.modules["rlm.bash"]


def setUpModule():
    # Never let a test open the developer's real ~/.beehive database.
    from db_fixture import init_db

    home = tempfile.TemporaryDirectory()
    unittest.addModuleCleanup(home.cleanup)
    init_db(Path(home.name), "internal/daemon/persistent_shells_db.go", "internal/core/journals_db.go")
    patcher = mock.patch.dict(os.environ, {"BEEHIVE_CODING_AGENT_DIR": home.name})
    patcher.start()
    unittest.addModuleCleanup(patcher.stop)




class BashTest(unittest.IsolatedAsyncioTestCase):
    async def test_activity_handles_are_scoped_and_tail_is_bounded(self):
        handle = bash("printf 'first\nsecond\n'; sleep 20")
        from rlm.bash import activity_request

        activity_id = handle._activity_id
        rows = activity_request("list")["activities"]
        listed = next(row for row in rows if row["id"] == activity_id)
        self.assertEqual(listed["pid"], handle.pid)
        self.assertIsNone(listed["exitCode"])
        self.assertIn("T", listed["startedAt"])
        for _ in range(100):
            if "second" in activity_request("tail", activity_id, 1)["tail"]:
                break
            await asyncio.sleep(0.01)
        self.assertEqual(activity_request("tail", activity_id, 1)["tail"], "second")
        self.assertEqual(activity_request("kill", activity_id)["killed"], True)
        await handle
        await handle._wait_reaped()
        finished = next(
            row for row in activity_request("list")["activities"] if row["id"] == activity_id
        )
        self.assertEqual(finished["status"], "finished")
        self.assertIsInstance(finished["exitCode"], int)
        with self.assertRaises(KeyError):
            activity_request("kill", "not-a-handle")
        with self.assertRaises(ValueError):
            activity_request("tail", activity_id, 201)
        self.assertFalse(activity_request("kill", activity_id)["killed"])

    async def test_activity_tail_frame_stays_under_the_wire_cap(self):
        # json escaping can expand one byte to six (\uXXXX), so the cap
        # must hold on the serialized frame, not the decoded slice.
        handle = bash('python3 -c "print(chr(0) * 20000)"')
        await handle
        from rlm.bash import activity_request

        activity_id = handle._activity_id
        tail = activity_request("tail", activity_id, 200)["tail"]
        self.assertGreater(len(tail), 0)
        self.assertLessEqual(len(json.dumps({"tail": tail})), 16_384)

    async def test_activity_list_frame_stays_under_the_wire_cap(self):
        handles = [bash("sleep 3 # " + str(index) * 80) for index in range(30)]
        try:
            from rlm.bash import activity_request

            rows = activity_request("list")["activities"]
            self.assertGreater(len(rows), 1)
            self.assertLessEqual(len(json.dumps({"activities": rows})), 16_384)
            self.assertTrue(all(len(row["command"]) <= 512 for row in rows))
        finally:
            for handle in handles:
                handle.kill()

    async def test_activity_tail_keeps_the_newest_output_under_the_cap(self):
        # Escaped output shrinks from the oldest end: the newest line is
        # always the surviving one.
        handle = bash('python3 -c "print(chr(0) * 20000); print(chr(65) * 8)"')
        await handle
        from rlm.bash import activity_request

        activity_id = handle._activity_id
        tail = activity_request("tail", activity_id, 200)["tail"]
        self.assertTrue(tail.endswith("AAAAAAAA"), tail[-60:])
        self.assertLessEqual(len(json.dumps({"tail": tail})), 16_384)

    async def test_await_returns_result(self):
        result = await bash("echo hi")
        self.assertEqual(result.exit_code, 0)
        self.assertIn("hi", result.output)
        self.assertGreaterEqual(result.duration, 0)

        handle = bash("echo again")
        awaited = await handle
        self.assertEqual(handle.poll(), awaited)


    async def test_status_pipe_survives_high_fds_and_strict_posix_shell(self):
        # Regression: dash rejects multi-digit fds in redirections at parse
        # time, so the script must never reference the raw status-pipe fd.
        dummies = [os.open(os.devnull, os.O_RDONLY) for _ in range(30)]
        self.addCleanup(lambda: [os.close(fd) for fd in dummies])
        if os.path.exists("/bin/dash"):
            with mock.patch.dict(os.environ, {"BEEHIVE_BASH_SHELL": "/bin/dash"}):
                result = await bash("echo ok")
            self.assertEqual(result.exit_code, 0)
            self.assertIn("ok", result.output)
        result = await bash("echo ok-default")
        self.assertEqual(result.exit_code, 0)
        self.assertIn("ok-default", result.output)

    async def test_backgrounded_tail_and_kill(self):
        handle = bash("echo start; sleep 30")
        self.assertIsNone(handle.poll())
        for _ in range(100):
            if "start" in handle.tail():
                break
            await asyncio.sleep(0.05)
        self.assertIn("start", handle.tail())
        self.assertTrue(handle.running)
        handle.kill(grace=0.2)
        result = await asyncio.wait_for(handle, timeout=5)
        self.assertNotEqual(result.exit_code, 0)

    async def test_kill_escalates_to_sigkill(self):
        handle = bash("trap '' TERM; echo up; sleep 30")
        for _ in range(100):
            if "up" in handle.output():
                break
            await asyncio.sleep(0.05)
        handle.kill(grace=0.2)
        result = await asyncio.wait_for(handle, timeout=10)
        self.assertEqual(result.exit_code, -9)

    async def test_buffer_cap_keeps_head_and_tail(self):
        result = await bash("seq 1 400000")
        self.assertLessEqual(len(result.output), 2 * 1024 * 1024 + 256)
        self.assertTrue(result.output.startswith("1\n"))
        self.assertIn("400000", result.output)
        self.assertIn("bytes dropped", result.output)

    def test_child_env_is_non_interactive(self):
        """Agent shells have no usable stdin: interactive prompts (git commit
        opening $EDITOR, credential asks, pagers) can only hang. _child_env()
        must neutralize them, overriding inherited terminal settings."""
        with mock.patch.dict(
            os.environ,
            {
                "EDITOR": "vim",
                "PAGER": "less",
                "GIT_SEQUENCE_EDITOR": "vim",
                "GIT_ASKPASS": "/usr/bin/git-credential-manager",
                "SSH_ASKPASS_REQUIRE": "force",
            },
        ):
            env = bash_module._child_env()
        self.assertEqual(env["GIT_EDITOR"], "true")
        self.assertEqual(env["GIT_SEQUENCE_EDITOR"], "true")
        self.assertEqual(env["EDITOR"], "true")
        self.assertEqual(env["VISUAL"], "true")
        self.assertEqual(env["GIT_TERMINAL_PROMPTS"], "0")
        self.assertEqual(env["GIT_ASKPASS"], "true")
        self.assertEqual(env["SSH_ASKPASS_REQUIRE"], "never")
        self.assertEqual(env["PAGER"], "cat")
        self.assertEqual(env["GIT_PAGER"], "cat")
        self.assertEqual(env["DEBIAN_FRONTEND"], "noninteractive")

    async def test_spawned_shell_receives_non_interactive_env(self):
        handle = bash(
            'echo "$GIT_EDITOR|$GIT_SEQUENCE_EDITOR|$GIT_TERMINAL_PROMPTS|$GIT_ASKPASS|$SSH_ASKPASS_REQUIRE"'
        )
        result = await handle
        self.assertEqual(result.exit_code, 0)
        self.assertIn("true|true|0|true|never", result.output)

    async def test_env_prefix_and_journal(self):
        with tempfile.TemporaryDirectory() as tmp:
            journal = os.path.join(tmp, "journal.jsonl")
            _init_orphan_db(tmp)
            with mock.patch.dict(
                os.environ,
                {
                    "BEEHIVE_BASH_COMMAND_PREFIX": "echo prefixed",
                    "BEEHIVE_CODING_AGENT_DIR": tmp,
                    "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL": journal,
                    "BEEHIVE_KERNEL_OWNER_PID": str(os.getpid()),
                },
            ):
                handle = bash('echo "$NO_COLOR $TERM"')
                result = await handle
                # The inactive record lands slightly after finalize, once the group exits.
                records = await _poll_journal(journal, handle.pid, count=2)
            self.assertEqual(result.exit_code, 0)
            lines = result.output.splitlines()
            self.assertEqual(lines[0], "prefixed")
            self.assertIn("1 dumb", lines[1])

            self.assertEqual([r["active"] for r in records], [False])
            for record in records:
                self.assertEqual(record["ownerPid"], os.getpid())
                self.assertEqual(record["kernelPid"], os.getpid())

    async def test_await_returns_when_shell_backgrounds_child(self):
        with tempfile.TemporaryDirectory() as tmp:
            journal = os.path.join(tmp, "journal.jsonl")
            _init_orphan_db(tmp)
            with mock.patch.dict(
                os.environ,
                {
                    "BEEHIVE_CODING_AGENT_DIR": tmp,
                    "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL": journal,
                    "BEEHIVE_KERNEL_OWNER_PID": str(os.getpid()),
                },
            ):
                handle = bash("echo fg; sleep 30 &")
                result = await asyncio.wait_for(handle, timeout=5)
                self.assertEqual(result.exit_code, 0)
                self.assertIn("fg", result.output)
                # The shell stays alive as group leader, anchoring its background job.
                os.killpg(handle.pid, 0)
                records = await _poll_journal(journal, handle.pid, count=1)
                self.assertTrue(records[-1]["active"])
                handle.kill(signal.SIGKILL)
                records = await _poll_journal(journal, handle.pid, count=2)
            self.assertFalse(records[-1]["active"])

    async def test_early_shell_exit_returns_and_kills_group(self):
        handle = bash("sleep 30 & exit 7")
        result = await asyncio.wait_for(handle, timeout=5)
        self.assertEqual(result.exit_code, 7)
        # The leader died without draining, so the stale group must be killed.
        await _poll_group_dead(handle.pid)

    async def test_term_ignoring_child_is_escalated(self):
        with tempfile.TemporaryDirectory() as tmp:
            journal = os.path.join(tmp, "journal.jsonl")
            _init_orphan_db(tmp)
            with mock.patch.dict(
                os.environ,
                {
                    "BEEHIVE_CODING_AGENT_DIR": tmp,
                    "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL": journal,
                    "BEEHIVE_KERNEL_OWNER_PID": str(os.getpid()),
                },
            ):
                handle = bash("sh -c 'trap \"\" TERM; echo ready; sleep 30' &")
                await asyncio.wait_for(handle, timeout=5)
                for _ in range(100):
                    if "ready" in handle.output():
                        break
                    await asyncio.sleep(0.05)
                handle.kill(signal.SIGTERM)
                records = await _poll_journal(journal, handle.pid, count=2, timeout=10)
            self.assertFalse(records[-1]["active"])
            await _poll_group_dead(handle.pid)

    async def test_delivered_status_wins_when_shell_dies_during_completion(self):
        entered = threading.Event()
        release = threading.Event()
        original = bash_module.BashHandle._wait_for_completion

        def held_completion(handle_self):
            output = original(handle_self)
            entered.set()
            release.wait(10)
            return output

        with mock.patch.object(
            bash_module.BashHandle, "_wait_for_completion", held_completion
        ):
            # Background job keeps the shell alive in `wait` after status 0 is delivered.
            handle = bash("sleep 30 & true")
            try:
                self.assertTrue(await asyncio.to_thread(entered.wait, 5))
                os.kill(handle.pid, signal.SIGTERM)
                # _watch must fully finish its finalize decision while _report is held.
                for _ in range(200):
                    with bash_module._live_lock:
                        if handle not in bash_module._live_handles:
                            break
                    await asyncio.sleep(0.05)
                else:
                    self.fail("watcher did not complete while reporter was held")
            finally:
                release.set()
            result = await asyncio.wait_for(handle, timeout=5)
        self.assertEqual(result.exit_code, 0)

    async def test_delivered_status_wins_when_reporter_is_slow(self):
        parsed = threading.Event()
        release = threading.Event()
        original = bash_module.BashHandle._read_status

        def slow_read(handle_self):
            # Pause after read+parse but before the status is reserved, longer
            # than the old 1.0s _watch timeout, while the shell dies.
            status = original(handle_self)
            parsed.set()
            release.wait(10)
            return status

        with mock.patch.object(bash_module.BashHandle, "_read_status", slow_read):
            # Background job keeps the shell alive in `wait` after status 0 is written.
            handle = bash("sleep 30 & true")
            try:
                self.assertTrue(await asyncio.to_thread(parsed.wait, 5))
                os.kill(handle.pid, signal.SIGTERM)
                # Outlast the old timeout so a timed wait would have finalized -15.
                await asyncio.sleep(1.5)
                self.assertIsNone(handle.poll())
            finally:
                release.set()
            result = await asyncio.wait_for(handle, timeout=5)
        self.assertEqual(result.exit_code, 0)

    async def test_status_survives_pipe_fds_above_fd_setsize(self):
        # select.select() rejects fds >= FD_SETSIZE (1024); the delivered status
        # must still win when the status/wake pipes land above that boundary.
        limits = resource.getrlimit(resource.RLIMIT_NOFILE)
        if limits[0] < 1100:
            try:
                resource.setrlimit(resource.RLIMIT_NOFILE, (1100, limits[1]))
            except (ValueError, OSError):
                self.skipTest("cannot raise RLIMIT_NOFILE above FD_SETSIZE")
            self.addCleanup(resource.setrlimit, resource.RLIMIT_NOFILE, limits)
        held: list[int] = []
        self.addCleanup(lambda: [os.close(fd) for fd in held])
        while True:
            fd = os.open(os.devnull, os.O_RDONLY)
            held.append(fd)
            if fd >= 1024:
                break
        handle = bash("echo hi; sleep 30 & true")
        self.addCleanup(handle.kill, signal.SIGKILL)
        result = await asyncio.wait_for(handle, timeout=5)
        self.assertEqual(result.exit_code, 0)
        self.assertIn("hi", result.output)

    async def test_awaits_do_not_hold_executor_threads(self):
        loop = asyncio.get_running_loop()
        executor = ThreadPoolExecutor(max_workers=1)
        loop.set_default_executor(executor)
        tasks = [asyncio.ensure_future(bash("sleep 0.5")._wait()) for _ in range(3)]
        await asyncio.sleep(0.1)
        # Old executor-parked waits would deadlock this 1-thread pool.
        value = await asyncio.wait_for(loop.run_in_executor(None, lambda: 42), timeout=0.3)
        self.assertEqual(value, 42)
        results = await asyncio.gather(*tasks)
        self.assertTrue(all(r.exit_code == 0 for r in results))

    def test_buffer_tail_retention_is_exact(self):
        buffer = bash_module._BoundedBuffer()
        buffer.write(b"x" * bash_module._HEAD_CAP)
        buffer.write(b"a" * bash_module._TAIL_CAP)
        buffer.write(b"b" * 1000)
        self.assertEqual(buffer._tail_size, bash_module._TAIL_CAP)
        text = buffer.text()
        self.assertTrue(text.endswith("b" * 1000))
        self.assertIn("a" * 1000 + "b" * 1000, text)

    async def test_running_reflects_group_liveness(self):
        handle = bash("echo fg; sleep 30 &")
        result = await asyncio.wait_for(handle, timeout=5)
        self.assertEqual(result.exit_code, 0)
        # The foreground result is in, but the group still anchors `sleep 30 &`.
        self.assertIsNotNone(handle.poll())
        self.assertTrue(handle.running)
        handle.kill(signal.SIGKILL)
        for _ in range(100):
            if not handle.running:
                break
            await asyncio.sleep(0.05)
        self.assertFalse(handle.running)







    async def test_background_handle_survives_cancel_of_creating_context(self):
        handles: list[bash_module.BashHandle] = []

        async def run_background():
            h = bash("sleep 30")
            handles.append(h)
            h.pid  # released as a deliberate background handle
            await asyncio.sleep(10)

        task = asyncio.ensure_future(run_background())
        await asyncio.sleep(0.3)
        task.cancel()
        with self.assertRaises(asyncio.CancelledError):
            await task
        handle = handles[0]
        try:
            os.killpg(handle._pid, 0)  # still alive
        finally:
            handle.kill(signal.SIGKILL)
        await asyncio.wait_for(handle, timeout=5)

    async def test_cancelling_await_on_released_handle_does_not_kill(self):
        handle = bash("sleep 30")
        self.assertTrue(handle.running)  # release as background handle

        async def wait_for_it():
            await handle

        task = asyncio.ensure_future(wait_for_it())
        await asyncio.sleep(0.3)
        task.cancel()
        with self.assertRaises(asyncio.CancelledError):
            await task
        try:
            os.killpg(handle._pid, 0)  # still alive
        finally:
            handle.kill(signal.SIGKILL)
        await asyncio.wait_for(handle, timeout=5)

    async def test_second_await_after_cancelled_oneshot_only_waits(self):
        handle = bash("echo done")
        # First await consumes the one-shot ownership; later awaits only wait.
        result = await handle
        self.assertEqual(result.exit_code, 0)
        self.assertTrue(handle._released)
        again = await handle
        self.assertEqual(again, result)

    async def test_second_cancel_during_cleanup_still_confirms_group_death(self):
        # Python 3.11: an await inside an except-CancelledError block of a
        # cancelled task is re-cancelled immediately; the shielded confirm task
        # must survive repeated cancels and the group must be dead on return.
        pids: list[int] = []
        original_init = bash_module.BashHandle.__init__

        def capturing_init(handle_self, command, *args, **kwargs):
            original_init(handle_self, command, *args, **kwargs)
            pids.append(handle_self._pid)

        async def run_oneshot():
            await bash("trap '' TERM; sleep 30")

        with mock.patch.object(bash_module, "_CANCEL_TERM_GRACE", 0.2):
            with mock.patch.object(bash_module.BashHandle, "__init__", capturing_init):
                task = asyncio.ensure_future(run_oneshot())
                await asyncio.sleep(0.2)
                task.cancel()
                await asyncio.sleep(0.05)
                task.cancel()  # lands inside the cleanup awaits
                await asyncio.sleep(0.05)
                task.cancel()
                with self.assertRaises(asyncio.CancelledError):
                    await task
        with self.assertRaises(ProcessLookupError):
            os.killpg(pids[0], 0)


    async def test_pump_delayed_past_old_quiescence_bound_captures_all_output(self):
        # The ordered sentinel must wait through a pump delay beyond the old 500 ms bound.
        original_write = bash_module._BoundedBuffer.write
        delayed_once = threading.Event()

        def delayed_write(buffer_self, chunk):
            if not delayed_once.is_set():
                delayed_once.set()
                time.sleep(0.7)
            original_write(buffer_self, chunk)

        with mock.patch.object(bash_module._BoundedBuffer, "write", delayed_write):
            result = await asyncio.wait_for(bash("printf delayed-output-complete"), timeout=5)
        self.assertEqual(result.exit_code, 0)
        self.assertEqual(result.output, "delayed-output-complete")

    async def test_completion_marker_split_across_reads_is_removed(self):
        with mock.patch.object(bash_module, "_READ_CHUNK", 7):
            result = await asyncio.wait_for(bash("printf exact-pre-fence-output"), timeout=5)
        self.assertEqual(result.output, "exact-pre-fence-output")

    async def test_slow_pump_does_not_lose_foreground_output(self):
        # Finalization waits for the pump to parse the ordered sentinel.
        original_pump = bash_module.BashHandle._pump

        def slow_pump(handle_self):
            time.sleep(0.3)
            original_pump(handle_self)

        with mock.patch.object(bash_module.BashHandle, "_pump", slow_pump):
            result = await asyncio.wait_for(bash("printf slow-pump-x"), timeout=5)
        self.assertEqual(result.exit_code, 0)
        self.assertIn("slow-pump-x", result.output)

    async def test_sentinel_like_output_and_echoed_wrapper_do_not_truncate(self):
        token = "0123456789abcdef" * 4
        raw_lookalike = "\x1ebeehive-complete:not-this-invocation\x1f"
        command = (
            "set -x\n"
            "printf '\\036beehive-complete:not-this-invocation\\037'\n"
            "if [ -r /proc/$$/cmdline ]; then cat /proc/$$/cmdline; fi\n"
            "printf '\\nafter-sentinel-lookalike\\n'"
        )
        with mock.patch.object(bash_module.secrets, "token_hex", return_value=token):
            result = await asyncio.wait_for(bash(command), timeout=5)
        actual_marker = (
            bash_module._COMPLETION_PREFIX + token.encode() + bash_module._COMPLETION_SUFFIX
        )
        self.assertIn(raw_lookalike, result.output)
        self.assertIn("after-sentinel-lookalike", result.output)
        self.assertNotIn(actual_marker.decode(), result.output)

    async def test_user_alias_cannot_replace_completion_emitter(self):
        if os.path.basename(bash_module._shell()) != "bash":
            self.skipTest("bash alias expansion semantics")
        handle = bash(
            "shopt -s expand_aliases; alias command='printf alias-expanded'; sleep 30 &"
        )
        try:
            result = await asyncio.wait_for(handle, timeout=5)
            self.assertEqual(result.exit_code, 0)
            self.assertNotIn("alias-expanded", result.output)
        finally:
            handle.kill(signal.SIGKILL)
            await _poll_group_dead(handle.pid)

    async def test_user_function_cannot_replace_completion_emitter(self):
        # The backslash in `\command` defeats alias expansion only: a shell
        # function named `command` would otherwise swallow both fence frames
        # and wedge the await behind the background job until shell death.
        handle = bash("command() { printf function-expanded; }; sleep 30 &")
        try:
            result = await asyncio.wait_for(handle, timeout=5)
            self.assertEqual(result.exit_code, 0)
            self.assertNotIn("function-expanded", result.output)
        finally:
            handle.kill(signal.SIGKILL)
            await _poll_group_dead(handle.pid)

    async def test_shell_killed_before_sentinel_finalizes_from_exit(self):
        result = await asyncio.wait_for(
            bash("printf output-before-shell-kill; kill -KILL $$"), timeout=5
        )
        self.assertEqual(result.exit_code, -signal.SIGKILL)
        self.assertIn("output-before-shell-kill", result.output)

    async def test_relative_bash_shell_override_rejected(self):
        with mock.patch.dict(os.environ, {"BEEHIVE_BASH_SHELL": "bash"}):
            with self.assertRaises(ValueError):
                bash("echo hi")














    def test_darwin_start_id_uses_absolute_ps(self):
        completed = mock.Mock(stdout="Mon Jan  1 00:00:00 2026\n")
        with mock.patch.object(bash_module.sys, "platform", "darwin"):
            with mock.patch("builtins.open", side_effect=OSError):
                with mock.patch.object(bash_module.subprocess, "run", return_value=completed) as run:
                    self.assertEqual(
                        bash_module._process_start_id(1234), "ps:Mon Jan  1 00:00:00 2026"
                    )
        self.assertEqual(run.call_args.args[0][0], "/bin/ps")



    async def test_journal_configured_but_unwritable_stays_best_effort(self):
        # TS parity (#2524): a journal that cannot be written means the
        # command runs untracked, never that the spawn dies.
        with tempfile.TemporaryDirectory() as tmp:
            marker = os.path.join(tmp, "marker")
            with mock.patch.dict(
                os.environ,
                {
                    "BEEHIVE_CODING_AGENT_DIR": tmp,
                    "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL": tmp,  # database has no schema
                    "BEEHIVE_KERNEL_OWNER_PID": str(os.getpid()),
                },
            ):
                result = await asyncio.wait_for(bash(f"touch {marker}"), timeout=5)
            self.assertEqual(result.exit_code, 0)
            self.assertTrue(os.path.exists(marker))

    async def test_journal_bad_owner_pid_rejects(self):
        with tempfile.TemporaryDirectory() as tmp:
            journal = os.path.join(tmp, "journal.jsonl")
            with mock.patch.dict(
                os.environ,
                {
                    "BEEHIVE_CODING_AGENT_DIR": tmp,
                    "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL": journal,
                    "BEEHIVE_KERNEL_OWNER_PID": "notanint",
                },
            ):
                with self.assertRaises(RuntimeError):
                    bash("echo hi")

    def test_journal_persists_latest_process_state(self):
        with tempfile.TemporaryDirectory() as tmp:
            _init_orphan_db(tmp)
            journal = os.path.join(tmp, "journal.jsonl")
            with mock.patch.dict(os.environ, {"BEEHIVE_CODING_AGENT_DIR": tmp,
                                  "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL": journal,
                                  "BEEHIVE_KERNEL_OWNER_PID": str(os.getpid())}):
                self.assertTrue(bash_module._record_journal(os.getpid(), active=True))
                with sqlite3.connect(os.path.join(tmp, "beehive.db")) as conn:
                    active = json.loads(conn.execute("SELECT payload FROM journals_orphans").fetchone()[0])
                self.assertTrue(active["active"])
                self.assertTrue(active["processStartId"].startswith(("proc:", "ps:")))
                self.assertTrue(bash_module._record_journal(os.getpid(), active=False))
                with sqlite3.connect(os.path.join(tmp, "beehive.db")) as conn:
                    rows = conn.execute("SELECT payload FROM journals_orphans").fetchall()
                self.assertEqual(len(rows), 1)
                self.assertFalse(json.loads(rows[0][0])["active"])
                self.assertFalse(os.path.exists(journal))

    async def test_unconfigured_journal_stays_permissive(self):
        # Permissiveness is about configuration, not start-id availability.
        with mock.patch.object(bash_module, "_process_start_id", return_value=None):
            result = await bash("echo ok")
        self.assertEqual(result.exit_code, 0)
        self.assertIn("ok", result.output)


class BoundedAwaitTest(unittest.IsolatedAsyncioTestCase):
    """The yield-window contract: with completion notices wired (the kernel
    bootstrap call) an await degrades to the live handle past the window;
    without them every await stays unbounded (nothing wakes a collector)."""

    def _wire_notices(self) -> None:
        bash_module._set_completion_notices_wired(True)
        self.addCleanup(bash_module._set_completion_notices_wired, False)
        bash_module._degrade_hints_written = 0
        self.addCleanup(setattr, bash_module, "_degrade_hints_written", 0)

    @mock.patch.object(bash_module, "_YIELD_AFTER_SECONDS", 0.3)
    async def test_bounded_await_degrades_to_a_snapshot(self):
        self._wire_notices()
        handle = bash("sleep 0.5")
        returned = await handle
        self.assertIsInstance(returned, bash_module.BashSnapshot)
        self.assertIs(returned.handle, handle)
        self.assertIsNone(returned.exit_code)
        self.assertTrue(returned.running)
        self.assertIsInstance(returned.output, str)
        # The prompt's collect idiom: re-awaiting the live handle returns the
        # final result once the command finishes inside the window.
        result = await returned.handle
        self.assertEqual(result.exit_code, 0)

    @mock.patch.object(bash_module, "_YIELD_AFTER_SECONDS", 0.2)
    async def test_snapshot_running_turns_false_when_the_command_finishes(self):
        # Agents poll `while r.running: await asyncio.sleep(...)`; a frozen
        # snapshot made that loop spin forever.
        self._wire_notices()
        snapshot = await bash("sleep 0.4; printf done")
        self.assertTrue(snapshot.running)
        for _ in range(50):
            if not snapshot.running:
                break
            await asyncio.sleep(0.1)
        self.assertFalse(snapshot.running)
        self.assertEqual(snapshot.exit_code, 0)
        self.assertIn("done", snapshot.output)

    async def test_bounded_await_returns_the_result_within_the_window(self):
        self._wire_notices()
        result = await bash("printf quick")
        self.assertEqual(result.exit_code, 0)
        self.assertIn("quick", result.output)
        self.assertIs(result.running, False)

    @mock.patch.object(bash_module, "_YIELD_AFTER_SECONDS", 0.2)
    async def test_daemonless_await_ignores_the_bound(self):
        # No completion notices wired: no wake-up exists to collect a
        # degraded command, so the await stays unbounded.
        result = await bash("sleep 0.5")
        self.assertEqual(result.exit_code, 0)

    @mock.patch.object(bash_module, "_YIELD_AFTER_SECONDS", 0.3)
    async def test_cancelling_a_later_await_of_a_degraded_handle_only_waits(self):
        self._wire_notices()
        handle = bash("sleep 1.5")
        snapshot = await handle
        self.assertIsInstance(snapshot, bash_module.BashSnapshot)

        async def consume():
            return await handle

        task = asyncio.create_task(consume())
        await asyncio.sleep(0.2)
        task.cancel()
        with self.assertRaises(asyncio.CancelledError):
            await task
        # The degrade released the handle: a cancelled later await stops
        # waiting without killing the still-running command.
        self.assertTrue(handle.running)
        result = await asyncio.wait_for(handle._wait(), 10)
        self.assertEqual(result.exit_code, 0)

    @mock.patch.object(bash_module, "_YIELD_AFTER_SECONDS", 0.2)
    async def test_degrade_hints_are_budgeted_to_the_first_three(self):
        self._wire_notices()
        handles = []
        hints = io.StringIO()
        with mock.patch.object(sys, "stderr", hints):
            for _ in range(5):
                handle = bash("sleep 3")
                handles.append(handle)
                self.assertIsInstance(await handle, bash_module.BashSnapshot)
        for handle in handles:
            handle.kill(grace=0.1)
        self.assertEqual(hints.getvalue().count("still running after"), 3)


async def _poll_group_dead(pgid: int, timeout: float = 5.0) -> None:
    deadline = asyncio.get_running_loop().time() + timeout
    while asyncio.get_running_loop().time() < deadline:
        try:
            os.killpg(pgid, 0)
        except ProcessLookupError:
            return
        except PermissionError:
            pass  # transient teardown state on macOS
        await asyncio.sleep(0.05)
    raise AssertionError(f"process group {pgid} still alive after {timeout}s")


def _init_orphan_db(home: str) -> None:
    with sqlite3.connect(os.path.join(home, "beehive.db")) as conn:
        conn.execute("CREATE TABLE journals_orphans (journal TEXT NOT NULL, owner_pid INTEGER NOT NULL, pid INTEGER NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(journal, owner_pid, pid))")


async def _poll_journal(path: str, pid: int, count: int, timeout: float = 2.0) -> list[dict]:
    deadline = asyncio.get_running_loop().time() + timeout
    records: list[dict] = []
    database = os.path.join(os.environ["BEEHIVE_CODING_AGENT_DIR"], "beehive.db")
    while asyncio.get_running_loop().time() < deadline:
        with sqlite3.connect(database) as conn:
            rows = conn.execute("SELECT payload FROM journals_orphans WHERE pid=?", (pid,)).fetchall()
        records = [json.loads(row[0]) for row in rows]
        if records and records[0]["active"] == (count == 1):
            return records
        await asyncio.sleep(0.05)
    return records


@unittest.skipUnless(os.name == "posix", "persistent shells are POSIX-only")
class PersistentBashTest(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        agent_dir = tempfile.mkdtemp()
        self.journal = os.path.join(agent_dir, "journal.jsonl")
        self.home = os.path.join(agent_dir, "persistent-shells")
        self.pgids: list[int] = []
        env = mock.patch.dict(
            os.environ,
            {
                "BEEHIVE_CODING_AGENT_DIR": agent_dir,
                "RLM_SESSION_ID": "own-session",
            },
        )
        env.start()
        self.addCleanup(env.stop)
        from db_fixture import init_db
        from pathlib import Path
        init_db(Path(agent_dir), "internal/daemon/persistent_shells_db.go", "internal/core/journals_db.go")

    def tearDown(self):
        # Persistent shells survive by design: never leak one out of a test.
        for pgid in self.pgids:
            try:
                os.killpg(pgid, signal.SIGKILL)
            except ProcessLookupError:
                pass

    def records(self):
        return bash_module._session_records(self.home, "own-session")

    def files(self):
        try:
            return sorted(os.listdir(self.home))
        except FileNotFoundError:
            return []

    def handle_for(self, pid):
        return next((h for h in bash_module.persistent_shells() if h.pid == pid), None)

    async def wait_for(self, predicate, timeout=10.0):
        deadline = time.monotonic() + timeout
        while not predicate():
            self.assertLess(time.monotonic(), deadline)
            await asyncio.sleep(0.05)

    async def test_unread_persistent_result_remains_listed_past_history_cap(self):
        from collections import deque

        evicted = threading.Event()

        class TrackingOrder(deque):
            def popleft(self):
                value = super().popleft()
                evicted.set()
                return value

        with mock.patch.object(bash_module, "_activity_handles", {}), \
             mock.patch.object(bash_module, "_activity_order", TrackingOrder()), \
             mock.patch.object(bash_module, "_ACTIVITY_HISTORY_CAP", 1):
            first = bash("printf first", persistent=True)
            second = bash("printf second", persistent=True)
            self.pgids.extend((first.pid, second.pid))
            self.assertTrue(await asyncio.wait_for(asyncio.to_thread(evicted.wait), 5))
            self.assertEqual({h._activity_id for h in bash_module.persistent_shells()},
                             {first._activity_id, second._activity_id})
            await first
            await second
            self.assertLessEqual(len(bash_module.persistent_shells()), 1)

    async def test_unread_persistent_result_survives_kernel_restart(self):
        handle = bash("printf durable", persistent=True)
        self.pgids.append(handle.pid)
        self.assertTrue(await asyncio.wait_for(asyncio.to_thread(handle._done.wait), 5))
        self.assertTrue(any(record["id"] == handle._activity_id for record in self.records()))
        # A fresh kernel reconstructs from the files, without reading the old handle.
        with mock.patch.object(bash_module, "_reap_persistent_group", return_value=True):
            bash_module._rehydrate_persistent_shells()
            recovered = [h for h in bash_module.persistent_shells() if h._activity_id == handle._activity_id][-1]
            self.assertEqual((await asyncio.wait_for(recovered, 5)).output, "durable")

    async def test_restart_retries_only_unaccepted_persistent_notices(self):
        from rlm import repl

        pid = 12345
        self.write_record(self.record("a" * 32, pid, "proc:gone"))
        request = mock.AsyncMock(side_effect=[{"status": "error"}, {"status": "ok"}, {"status": "ok"}])
        with mock.patch.object(repl, "is_active", return_value=True), \
             mock.patch.object(repl, "host_request", request), \
             mock.patch.object(bash_module, "_shell_identity", return_value=False), \
             mock.patch.object(bash_module, "_reap_persistent_group", return_value=True), \
             mock.patch.object(sys, "stderr", io.StringIO()):
            for _ in range(3):
                # Boot with a fresh registry and drain the notifier before the next restart.
                with mock.patch.object(bash_module, "_activity_handles", {}):
                    before = asyncio.all_tasks()
                    bash_module._rehydrate_persistent_shells()
                    handle = self.handle_for(pid)
                    await asyncio.gather(handle._wait(), *(asyncio.all_tasks() - before))

        notice = {"type": "bash.completed", "pid": pid, "command": "sleep 60", "exitCode": -1}
        self.assertEqual(request.await_args_list, [mock.call(notice)] * 2)
        self.assertEqual((await handle).output, "old output\n")
        self.assertEqual(self.records(), [])

    async def test_rejected_persistent_completion_reports_failure(self):
        from rlm import repl

        handle = object.__new__(bash_module.PersistentBashHandle)
        handle._wait = mock.AsyncMock(return_value=bash_module.BashResult(0, "result", 1.0))
        handle._creating_cell_finished = None
        handle._awaited_by_creating_cell = False
        handle._result_consumed = False
        handle.command = "echo result"
        handle._pid = 123
        stderr = io.StringIO()
        with mock.patch.object(repl, "is_active", return_value=True), \
             mock.patch.object(repl, "host_request", mock.AsyncMock(return_value={"status": "error", "error": "rejected"})), \
             mock.patch.object(sys, "stderr", stderr):
            await handle._notify_completion()
        self.assertIn("not accepted", stderr.getvalue())
        self.assertIn("rejected", stderr.getvalue())
        self.assertIn("123", stderr.getvalue())

    async def test_systemd_scope_is_only_used_for_persistent_shells(self):
        runner = os.path.join(os.path.dirname(self.home), "systemd-run")
        with open(runner, "w") as f:
            f.write("#!/bin/sh\nshift 6\nexec \"$@\"\n")
        os.chmod(runner, 0o700)
        popen = subprocess.Popen
        with mock.patch.dict(os.environ, {"INVOCATION_ID": "test", "BEEHIVE_BASH_SHELL": "/bin/sh"}), \
             mock.patch.object(bash_module.shutil, "which", return_value=runner), \
             mock.patch.object(bash_module.subprocess, "Popen", wraps=popen) as spawn:
            handle = bash("true", persistent=True)
            self.pgids.append(handle.pid)
            argv = spawn.call_args.args[0]
            self.assertEqual(argv[:5], [runner, "--user", "--scope", "--quiet", "--collect"])
            self.assertEqual(argv[5:7], ["--unit", "beehive-shell-" + handle._activity_id])
            self.assertEqual(argv[7:9], ["/bin/sh", "-c"])
            await handle
            ordinary = bash("true")
            self.pgids.append(ordinary.pid)
            self.assertEqual(spawn.call_args.args[0][0], "/bin/sh")
            await ordinary
            with mock.patch.object(bash_module.shutil, "which", return_value=None):
                unscoped = bash("true", persistent=True)
                self.pgids.append(unscoped.pid)
                self.assertEqual(spawn.call_args.args[0][0], "/bin/sh")
                await unscoped
            with mock.patch.dict(os.environ):
                os.environ.pop("INVOCATION_ID")
                unscoped = bash("true", persistent=True)
                self.pgids.append(unscoped.pid)
                self.assertEqual(spawn.call_args.args[0][0], "/bin/sh")
                await unscoped

    async def test_scoped_shell_waits_until_scope_is_entered(self):
        root = os.path.dirname(self.home)
        runner, ready, gate = (os.path.join(root, name) for name in ("systemd-run", "ready", "gate"))
        os.mkfifo(gate)
        with open(runner, "w") as f:
            f.write(f"#!/bin/sh\necho ready > {shlex.quote(ready)}\nread -r line < {shlex.quote(gate)}\nshift 6\nexec \"$@\"\n")
        os.chmod(runner, 0o700)
        with mock.patch.dict(os.environ, {"INVOCATION_ID": "test", "BEEHIVE_BASH_SHELL": "/bin/sh"}), \
             mock.patch.object(bash_module.shutil, "which", return_value=runner):
            task = asyncio.create_task(asyncio.to_thread(bash, "true", persistent=True))
            await self.wait_for(lambda: os.path.exists(ready))
            try:
                self.assertFalse(task.done(), "returned before entering the persistent scope")
            finally:
                with open(gate, "w") as f:
                    f.write("go\n")
                handle = await task
                self.pgids.append(handle.pid)
                await handle

    async def test_scope_start_failure_is_reported(self):
        runner = os.path.join(os.path.dirname(self.home), "systemd-run")
        with open(runner, "w") as f:
            f.write("#!/bin/sh\necho scope-failed >&2\nexit 1\n")
        os.chmod(runner, 0o700)
        with mock.patch.dict(os.environ, {"INVOCATION_ID": "test", "BEEHIVE_BASH_SHELL": "/bin/sh"}), \
             mock.patch.object(bash_module.shutil, "which", return_value=runner):
            with self.assertRaisesRegex(RuntimeError, "could not enter systemd scope: scope-failed"):
                bash("true", persistent=True)
        self.assertEqual(self.files(), [])

    async def test_persistent_shell_survives_its_kernel_and_is_reattached(self):
        journal = self.journal
        child = (
            "from rlm import bash\n"
            "import asyncio, sys\n"
            "async def main():\n"
            "    await bash('true')\n"
            "    done = bash('echo first; sleep 1.5; echo second; exit 3', persistent=True)\n"
            "    held = bash('sleep 60', persistent=True)\n"
            "    print(done.pid, held.pid)\n"
            "asyncio.run(main())\n"
        )
        out = subprocess.run(
            [sys.executable, "-c", child],
            env={
                **os.environ,
                "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL": journal,
                "BEEHIVE_KERNEL_OWNER_PID": str(os.getpid()),
            },
            capture_output=True,
            text=True,
            check=True,
        ).stdout
        done_pid, held_pid = (int(pid) for pid in out.split())
        self.pgids += [done_pid, held_pid]
        # The kernel exited (atexit ran): only the one-shot bash() was journaled.
        from rlm import db
        with db.connect() as conn:
            journaled = {row[0] for row in conn.execute("SELECT pid FROM journals_orphans")}
        self.assertEqual(len(journaled), 1)
        self.assertNotIn(done_pid, journaled)
        self.assertNotIn(held_pid, journaled)
        os.killpg(held_pid, 0)
        self.assertEqual({r["sessionId"] for r in self.records()}, {"own-session"})

        bash_module._rehydrate_persistent_shells()
        done, held = self.handle_for(done_pid), self.handle_for(held_pid)
        self.assertTrue(done.running and held.running)
        rows = {row["pid"]: row for row in bash_module.activity_request("list")["activities"]}
        self.assertTrue(rows[held_pid]["persistent"])
        self.assertEqual(rows[held_pid]["status"], "running")
        await self.wait_for(lambda: done.output().startswith("first\n"))

        result = await done
        self.assertEqual(result.exit_code, 3)
        self.assertEqual(result.output, "first\nsecond\n")
        self.assertFalse(done.running)
        self.assertEqual(done.output(), "first\nsecond\n")
        self.assertEqual([r["pid"] for r in self.records()], [held_pid])
        self.assertEqual(len(self.files()), 1)

        # Re-attached before the notices were wired, its await still degrades:
        # the bound resolves at await time.
        bash_module._set_completion_notices_wired(True)
        self.addCleanup(bash_module._set_completion_notices_wired, False)
        with mock.patch.object(bash_module, "_YIELD_AFTER_SECONDS", 0.2):
            self.assertIsInstance(await held, bash_module.BashSnapshot)

        held.kill()
        await held
        await _poll_group_dead(held_pid)
        self.assertEqual(self.files(), [])

    async def test_fresh_persistent_shell_reports_through_files(self):
        go = os.path.join(os.path.dirname(self.home), "go")
        handle = bash(f"while [ ! -e {shlex.quote(go)} ]; do sleep 0.01; done; echo hi; exit 4", persistent=True)
        self.pgids.append(handle.pid)
        rows = {row["pid"]: row for row in bash_module.activity_request("list")["activities"]}
        self.assertTrue(rows[handle.pid]["persistent"])
        self.assertEqual([(r["pid"], r["sessionId"]) for r in self.records()], [(handle.pid, "own-session")])
        for path in [self.home, *(os.path.join(self.home, name) for name in self.files())]:
            self.assertEqual(os.stat(path).st_mode & 0o077, 0, path)
        open(go, "w").close()
        result = await handle
        self.assertEqual((result.exit_code, result.output), (4, "hi\n"))
        await self.wait_for(lambda: self.files() == [])
        self.assertEqual(handle.output(), "hi\n")
        plain = bash("true")
        rows = {row["pid"]: row for row in bash_module.activity_request("list")["activities"]}
        self.assertFalse(rows[plain.pid]["persistent"])
        await plain

    async def test_a_watched_leader_exit_kills_the_members_it_leaves_behind(self):
        handle = bash("( sleep 30 & ); exit 0", persistent=True)
        self.pgids.append(handle.pid)
        self.assertEqual((await handle).exit_code, 0)
        self.assertEqual(self.files(), [])
        await _poll_group_dead(handle.pid)

    async def test_persistent_requires_a_saved_session(self):
        with mock.patch.dict(os.environ):
            del os.environ["RLM_SESSION_ID"]
            with self.assertRaises(RuntimeError):
                bash("true", persistent=True)

    def write_record(self, record, rc=None):
        os.makedirs(self.home, exist_ok=True)
        with open(os.path.join(self.home, f"{record['id']}.out"), "w") as f:
            f.write("old output\n")
        if rc is not None:
            with open(os.path.join(self.home, f"{record['id']}.rc"), "w") as f:
                f.write(f"{rc}\n")
        from rlm import db
        with db.write() as conn:
            conn.execute("INSERT INTO persistent_shells(id,pid,start_id,command,started_at,session_id) VALUES(?,?,?,?,?,?)",
                         tuple(record[key] for key in ("id", "pid", "startId", "command", "startedAt", "sessionId")))

    def record(self, shell_id, pid, start_id, session_id="own-session"):
        return {"id": shell_id, "pid": pid, "startId": start_id, "command": "sleep 60",
                "startedAt": "2026-01-01T00:00:00+00:00", "sessionId": session_id}

    def sleeper(self):
        proc = subprocess.Popen(["sleep", "60"], start_new_session=True)
        self.addCleanup(proc.wait)
        self.pgids.append(proc.pid)
        return proc

    async def test_another_sessions_shells_are_left_alone(self):
        live = self.sleeper()
        gone = subprocess.Popen(["true"])
        gone.wait()
        self.write_record(self.record("1" * 32, live.pid, bash_module._process_start_id(live.pid), "other"))
        self.write_record(self.record("2" * 32, gone.pid, "proc:1", "other"), rc=0)
        self.write_record(self.record("3" * 32, gone.pid, "proc:1", "other"))
        before = self.files()

        bash_module._rehydrate_persistent_shells()

        claimed = {h._activity_id for h in bash_module.persistent_shells()}
        self.assertFalse(claimed & {"1" * 32, "2" * 32, "3" * 32})
        self.assertEqual(self.files(), before)
        self.assertIsNone(live.poll())

    async def test_recycled_pid_is_never_claimed_or_signalled(self):
        stranger = self.sleeper()
        self.write_record(self.record("a" * 32, stranger.pid, "proc:not-this-process"))
        self.write_record(self.record("b" * 32, stranger.pid, "proc:not-this-process"), rc=7)

        bash_module._rehydrate_persistent_shells()
        # The shell that finished while no kernel ran surfaces once, finished.
        surfaced = [h for h in bash_module.persistent_shells() if h._activity_id == "b" * 32]
        self.assertEqual(len(surfaced), 1)
        result = await surfaced[0]
        self.assertEqual((result.exit_code, result.output), (7, "old output\n"))
        missing_status = next(h for h in bash_module.persistent_shells() if h._activity_id == "a" * 32)
        result = await missing_status
        self.assertEqual((result.exit_code, result.output), (-1, "old output\n"))
        self.assertIsNone(stranger.poll())
        await self.wait_for(lambda: self.files() == [])

    async def test_reattached_shell_whose_pid_is_recycled_finishes_without_a_signal(self):
        stranger = self.sleeper()
        self.write_record(self.record("d" * 32, stranger.pid, bash_module._process_start_id(stranger.pid)))
        bash_module._rehydrate_persistent_shells()
        handle = self.handle_for(stranger.pid)
        self.assertTrue(handle.running)
        # The shell died without a status and its pid now names another process.
        handle._start_id = "proc:not-this-process"
        self.assertEqual((await asyncio.wait_for(handle, 10)).exit_code, -1)
        self.assertIsNone(stranger.poll())
        await self.wait_for(lambda: self.files() == [])

    async def test_missing_persistent_output_is_reported_and_record_retained(self):
        shell_id = "d" * 32
        gone = subprocess.Popen(["true"])
        gone.wait()
        self.write_record(self.record(shell_id, gone.pid, "proc:gone"), rc=0)
        os.remove(os.path.join(self.home, f"{shell_id}.out"))
        with mock.patch.object(bash_module, "_reap_persistent_group", return_value=True):
            bash_module._rehydrate_persistent_shells()
            handle = self.handle_for(gone.pid)
            with self.assertRaises(FileNotFoundError):
                await asyncio.wait_for(handle, 5)
        self.assertTrue(any(record["id"] == shell_id for record in self.records()))

    async def test_completed_file_errors_settle_waiters_and_leave_records_recoverable(self):
        for kind in ("output", "status"):
            with self.subTest(kind=kind):
                shell_id = ("e" if kind == "output" else "f") * 32
                gone = subprocess.Popen(["true"])
                gone.wait()
                self.write_record(self.record(shell_id, gone.pid, "proc:gone"), rc=7)
                rc_path = os.path.join(self.home, f"{shell_id}.rc")
                if kind == "status":
                    with open(rc_path, "w") as status:
                        status.write("invalid status")
                fault = (
                    mock.patch.object(bash_module._OutputFile, "keep", side_effect=PermissionError("output denied"))
                    if kind == "output" else nullcontext()
                )
                with fault, mock.patch("threading.excepthook") as thread_error:
                    bash_module._rehydrate_persistent_shells()
                    handle = self.handle_for(gone.pid)
                    with self.assertRaises((PermissionError, ValueError)):
                        await asyncio.wait_for(handle, 5)
                    with self.assertRaises((PermissionError, ValueError)):
                        handle.poll()
                    snapshot = bash_module.BashSnapshot(handle)
                    with self.assertRaises((PermissionError, ValueError)):
                        _ = snapshot.exit_code
                    with self.assertRaises((PermissionError, ValueError)):
                        _ = snapshot.output
                    self.assertFalse(handle.running)
                    thread_error.assert_not_called()
                self.assertTrue(any(record["id"] == shell_id for record in self.records()))
                with open(rc_path, "w") as status:
                    status.write("7\n")
                bash_module._rehydrate_persistent_shells()
                recovered = self.handle_for(gone.pid)
                result = await asyncio.wait_for(recovered, 5)
                self.assertEqual((result.exit_code, result.output), (7, "old output\n"))
                await self.wait_for(lambda: self.files() == [])

    async def test_restart_retains_unverified_leaderless_groups_without_signalling(self):
        for recorded_status in (None, 7):
            with self.subTest(recorded_status=recorded_status):
                leader = subprocess.Popen(["sleep", "60"], process_group=0)
                self.pgids.append(leader.pid)
                member = subprocess.Popen(["sleep", "60"], process_group=leader.pid)
                self.addCleanup(member.wait)
                self.addCleanup(leader.wait)
                shell_id = ("8" if recorded_status is None else "9") * 32
                self.write_record(
                    self.record(shell_id, leader.pid, bash_module._process_start_id(leader.pid)),
                    rc=recorded_status,
                )
                leader.kill()
                leader.wait()
                with mock.patch.object(bash_module, "_signal_group", wraps=bash_module._signal_group) as signal_group:
                    bash_module._rehydrate_persistent_shells()
                    if recorded_status is not None:
                        handle = self.handle_for(leader.pid)
                        self.assertEqual((await asyncio.wait_for(handle, 5)).exit_code, recorded_status)
                    signal_group.assert_not_called()
                self.assertIsNone(member.poll())
                self.assertTrue(any(record["id"] == shell_id for record in self.records()))
                member.kill()
                member.wait()
                bash_module._remove_shell_files(self.home, shell_id)

    def test_restart_keeps_dead_group_record_if_cleanup_cannot_deliver(self):
        shell_id = "7" * 32
        self.write_record(self.record(shell_id, 424242, "proc:gone"))
        before = self.files()
        with mock.patch.object(bash_module, "_shell_identity", return_value=False):
            with mock.patch.object(bash_module.os, "kill", side_effect=ProcessLookupError):
                with mock.patch.object(bash_module.os, "killpg", side_effect=PermissionError):
                    bash_module._rehydrate_persistent_shells()
        self.assertEqual(self.files(), before)

    async def test_unreaped_dead_leader_does_not_leave_a_running_handle(self):
        if not (sys.platform.startswith("linux") or sys.platform == "darwin"):
            self.skipTest("native zombie checks cover Linux and macOS")
        leader = subprocess.Popen(
            ["/bin/sh", "-c", "read gate; exit 0"],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, start_new_session=True,
        )
        self.addCleanup(leader.wait)
        self.addCleanup(leader.kill)
        self.write_record(self.record("6" * 32, leader.pid, bash_module._process_start_id(leader.pid)))
        bash_module._rehydrate_persistent_shells()
        handle = self.handle_for(leader.pid)
        self.assertTrue(handle.running)
        leader.stdin.close()
        self.assertEqual(leader.stdout.read(), b"")  # observable exit, no waitpid
        leader.stdout.close()
        self.assertEqual((await asyncio.wait_for(handle, 5)).exit_code, -1)
        self.assertFalse(handle.running)
        leader.wait()

    def test_persistent_escalation_rechecks_the_identity(self):
        # A real registered process stands in for the reused PID: no signal may
        # reach it once its recorded identity changed or became unreadable.
        stranger = self.sleeper()
        handle = object.__new__(bash_module.PersistentBashHandle)
        handle._pid = stranger.pid
        handle._start_id = "proc:recycled"
        handle._reaped = False
        handle._kill_lock = threading.Lock()
        for identity in (False, None):
            with self.subTest(identity=identity):
                current = None if identity is None else "proc:stranger"
                with mock.patch.object(bash_module, "_process_start_id", return_value=current):
                    with mock.patch.object(bash_module, "_signal_group") as signal_group:
                        handle._force_kill()
                        signal_group.assert_not_called()
                self.assertIsNone(stranger.poll())

    async def test_cancelled_persistent_await_leaves_the_shell_running(self):
        handle = bash("sleep 60", persistent=True)
        self.pgids.append(handle.pid)
        waiter = asyncio.ensure_future(handle)
        started = asyncio.Event()

        async def observe_wait():
            started.set()
            return await waiter

        observed = asyncio.create_task(observe_wait())
        await started.wait()
        observed.cancel()
        with self.assertRaises(asyncio.CancelledError):
            await observed
        self.assertTrue(handle.running)
        os.kill(handle.pid, 0)
        self.assertEqual([record["pid"] for record in self.records()], [handle.pid])
        handle.kill()
        await asyncio.wait_for(handle, 5)

    def test_fresh_persistent_kill_refuses_a_recycled_pid(self):
        stranger = self.sleeper()
        handle = object.__new__(bash_module.PersistentBashHandle)
        handle._pid = stranger.pid
        handle._start_id = "proc:recycled"
        handle._proc = stranger  # fresh-handle path, but ownership has expired
        handle._reaped = False
        handle._kill_lock = threading.Lock()
        with mock.patch.object(bash_module, "_signal_group") as signal_group:
            handle.kill(signal.SIGKILL)
            signal_group.assert_not_called()
        self.assertIsNone(stranger.poll())

    async def test_dead_entry_is_surfaced_before_cleanup(self):
        gone = subprocess.Popen(["true"])
        gone.wait()
        self.write_record(self.record("c" * 32, gone.pid, "proc:1"))
        bash_module._rehydrate_persistent_shells()
        result = await self.handle_for(gone.pid)
        self.assertEqual((result.exit_code, result.output), (-1, "old output\n"))
        self.assertEqual(self.files(), [])


if __name__ == "__main__":
    unittest.main()
