"""Validation and compilation for factory specifications.

A continual-harness ``factory`` entry stores a declarative state machine of
subagent states in ``arguments["machine"]``: entry states (whose inputs
are all optional), guarded transitions between states, and bounded re-entry
(``max_entries``). The original DAG form in ``arguments["dag"]`` stays as
sugar: it compiles to machine form (each node becomes a state entered
once; a node's full effective dependency set compiles to ONE join
transition that waits for every predecessor, so fan-in nodes never start
after a single parent settles with a blocked second transition). Wait
states are specified for the communication series but gated here:
the watch host handlers (``rlm.watch.*``) do not exist yet, so a state
carrying a ``wait`` block is rejected at write time.

This module implements the write-time dry run for both forms -- the machine
validator, the dag-to-machine compiler, the unified entry point
(``validate_factory_spec`` detects the form), and a canonicalizer that
applies defaults and returns the canonical MACHINE form -- plus the
executor (``FactoryExecutor`` and the ``rlm.factory`` namespace:
run/status/stop/resume) that runs canonicalized machines through the
existing RLM supervisor: states are admitted with ``rlm.spawn``, settled
through ``rlm.collect``, and cancelled with ``rlm.delete_subagent``. The
supervisor owns the children; the executor owns the run state in kernel
memory. Runs do not survive a kernel restart (the registry lives in this
module's state); children are supervisor-owned and keep running, so
``rlm.list_subagents`` can still see them after a restart.

The full agent-facing reference — authoring rules, guards/joins/cycles,
foreach, budgets, stall detectors, and the ``rlm.factory`` API with worked
examples — is embedded in this module as ``FACTORY_HELP``;
``rlm.factory.help()`` returns it with no filesystem resolution, so
packaged kernels (where the repo layout is not adjacent) see the same
guide.

The namespace is opt-in: while the ``factory.enabled`` setting is off (the
default; the user turns it on in ``/settings``), every ``rlm.factory``
call except ``help()`` and every factory harness write refuses with one
clean message (``FACTORY_DISABLED_MESSAGE``), never a crash.
"""

from __future__ import annotations

from pathlib import Path
from typing import Any

from .factory_engine.spec import (
    MAX_GUARD_VALUE_DEPTH,
    RUN_MAX_CHILDREN_DEFAULT,
    RUN_MAX_PARALLEL_DEFAULT,
    SUBAGENT_NAME_MAX_LENGTH,
    canonicalize_factory_spec,
    compile_factory_dag,
    topological_order,
    validate_factory_machine,
    validate_factory_spec,
)
from .factory_engine.run_state import (
    ACTIVITY_ACTIONS,
    ACTIVITY_TIMEOUT_MS_CAP,
    ANSWER_BINDING_CAP,
    ANSWER_CAPTURE_CAP,
    BACKOFF_MAX_ATTEMPTS,
    EVENT_WINDOW,
    FACTORY_FRAME_CAP,
    FactoryRun,
    GRAPH_EVENTS_TAIL,
    GRAPH_RUNS_WINDOW,
    INFRA_VERIFY_QUIET_SECONDS,
    LAST_FIRED_WINDOW,
    POLL_TIMEOUT_MS,
    _child_name,
    _guard_passes,
    _parse_json_output,
    _spawn_label,
)
from .factory_engine.gate import (
    FACTORY_DISABLED_MESSAGE,
    factory_enabled,
    require_factory_enabled,
)
from .factory_engine.reporting import (
    _cap_factory_frame,
)
from .factory_engine.executor import (
    FactoryExecutor,
)
from .factory_engine.machine_library import (
    _single_line,
    machine_name_errors,
    MachineFile,
    MachineResolutionError,
    _scan_machine_library,
    export_factory_spec,
    export_library_machine,
    import_machine,
    list_machines,
    machine_description_errors,
    machine_library_dirs,
    parse_machine_file,
    render_machine_file,
    repo_machines_dir,
    resolve_machine,
    user_machines_dir,
)
from .factory_engine.help import (
    FACTORY_HELP,
)


__all__ = [
    "ACTIVITY_ACTIONS",
    "ACTIVITY_TIMEOUT_MS_CAP",
    "ANSWER_BINDING_CAP",
    "ANSWER_CAPTURE_CAP",
    "BACKOFF_MAX_ATTEMPTS",
    "EVENT_WINDOW",
    "FACTORY_DISABLED_MESSAGE",
    "FACTORY_FRAME_CAP",
    "FACTORY_HELP",
    "FactoryExecutor",
    "FactoryRun",
    "GRAPH_EVENTS_TAIL",
    "GRAPH_RUNS_WINDOW",
    "INFRA_VERIFY_QUIET_SECONDS",
    "LAST_FIRED_WINDOW",
    "MAX_GUARD_VALUE_DEPTH",
    "MachineFile",
    "MachineResolutionError",
    "POLL_TIMEOUT_MS",
    "RUN_MAX_CHILDREN_DEFAULT",
    "RUN_MAX_PARALLEL_DEFAULT",
    "SUBAGENT_NAME_MAX_LENGTH",
    "_cap_factory_frame",
    "_child_name",
    "_guard_passes",
    "_parse_json_output",
    "_scan_machine_library",
    "_spawn_label",
    "canonicalize_factory_spec",
    "cli_dispatch",
    "compile_factory_dag",
    "default_factory_executor",
    "export_factory_spec",
    "export_library_machine",
    "export_machine",
    "factory_enabled",
    "graph_factory",
    "import_machine",
    "list_machines",
    "machine_description_errors",
    "machine_library_dirs",
    "machine_name_errors",
    "parse_machine_file",
    "render_machine_file",
    "repo_machines_dir",
    "require_factory_enabled",
    "resolve_machine",
    "resume_factory",
    "run_factory",
    "status_factory",
    "stop_factory",
    "topological_order",
    "user_machines_dir",
    "validate_factory_machine",
    "validate_factory_spec",
    "watch_factory",
]


_DEFAULT_EXECUTOR: FactoryExecutor | None = None


def default_factory_executor() -> FactoryExecutor:
    """The process-wide executor behind the ``rlm.factory`` namespace.

    Tests that need an injected clock or sleep assign their own
    ``FactoryExecutor`` to ``factory._DEFAULT_EXECUTOR``; the namespace then
    routes through it.
    """
    global _DEFAULT_EXECUTOR
    if _DEFAULT_EXECUTOR is None:
        _DEFAULT_EXECUTOR = FactoryExecutor()
    return _DEFAULT_EXECUTOR


async def run_factory(spec_id: str, *, name: str | None = None) -> dict[str, Any]:
    """Validate a factory spec and start a nonblocking run of it.

    The argument names a stored factory entry (a runtime instance) first;
    when no entry carries that id, it resolves a machine from the library
    (repo directory first, user second) and runs the template directly:
    ``await rlm.factory.run("review-sweep")`` starts the library machine
    without creating a harness entry. Harness entries remain runtime
    instances; machines are templates.
    """
    require_factory_enabled()
    executor = default_factory_executor()
    harness = executor._resolve_harness()
    if harness.get("factory", spec_id) is None:
        try:
            machine, path = resolve_machine(spec_id)
        except MachineResolutionError as error:
            if error.broken:
                raise ValueError(
                    f"the library machine {spec_id!r} exists but is broken ({error})"
                ) from None
            raise ValueError(
                f"unknown factory spec {spec_id!r}: no stored factory entry and "
                f"no library machine with that name ({error})"
            ) from None
        except ValueError as error:
            # An id that is not a legal machine name (spaces, capitals) can
            # never resolve from the library either; the unknown-spec frame
            # must not lose the lookup to the name-rule sentence. Only the
            # name-rule error can arrive here: every library-file failure
            # (unreadable, non-UTF-8, unparseable, spec-invalid) is a
            # MachineResolutionError in the first except arm.
            raise ValueError(
                f"unknown factory spec {spec_id!r}: no stored factory entry, and "
                f"the id is not a valid machine name either ({error})"
            ) from None
        return await executor.run_machine(machine, machine_path=path, name=name)
    return await executor.run(spec_id, name=name)


async def status_factory(run_id: str) -> dict[str, Any]:
    """Return state states, the event window, elapsed time, and usage."""
    require_factory_enabled()
    return await default_factory_executor().status(run_id)


async def stop_factory(run_id: str) -> dict[str, Any]:
    """Cancel every running child of the run and mark it stopped."""
    require_factory_enabled()
    return await default_factory_executor().stop(run_id)


async def resume_factory(run_id: str) -> dict[str, Any]:
    """Resume a paused run (escalate, budget, or max_transitions pause).

    An escalate pause re-admits the failed entry as a fresh attempt of the
    same rendered prompt first; see ``FactoryExecutor.resume``.
    """
    require_factory_enabled()
    return await default_factory_executor().resume(run_id)


def graph_factory(ref: str | None = None, *, compact: bool = False) -> dict[str, Any]:
    """Return one machine's structure fused with live state (see
    ``FactoryExecutor.graph``): a live run id, a stored spec id, or no ref
    for every live run."""
    require_factory_enabled()
    return default_factory_executor().graph(ref, compact=compact)


async def watch_factory(
    run_id: str, timeout: float = 0.0, *, compact: bool = False
) -> dict[str, Any]:
    """Block until the run's state/instance shape changes or the bounded
    timeout elapses, then return the same fused snapshot ``graph()``
    returns plus ``changed``."""
    require_factory_enabled()
    return await default_factory_executor().watch(run_id, timeout, compact=compact)


def schedule_activity(request: dict[str, Any]) -> None:
    """Schedule one out-of-band ``factory_activity`` request on the running
    loop. The kernel's reader thread calls this (the frame bypasses the
    cell FIFO like ``bash_activity``); the activity runs as a loop task so
    a busy cell never delays the host bridge, and the reply frame lands
    when the activity settles."""
    import asyncio

    asyncio.get_running_loop().create_task(_run_activity(request))


async def _run_activity(request: dict[str, Any]) -> None:
    """Run one factory_activity request to completion and emit its reply."""
    from .repl import _send

    rid = request["id"]
    try:
        result = await default_factory_executor().activity(request)
    except Exception as exc:  # noqa: BLE001 - the reply lane must never hang
        # An internal executor error still answers: a dropped reply would
        # leave the host waiter on its timeout instead of the reason. The
        # error frame rides the same wire cap as the success frame — a
        # multi-megabyte reason (an unknown id carrying a huge value) must
        # never exceed the transport bound; the cap's fallback replaces it
        # with the loud wire-cap message when it cannot fit.
        frame: dict[str, Any] = {"event": "done", "id": rid, "status": "error", "reason": str(exc)}
        _cap_factory_frame(frame)
        _send(frame)
        return
    frame: dict[str, Any] = {"event": "done", "id": rid, "status": "ok", "result": result}
    _cap_factory_frame(frame)
    _send(frame)


def export_machine(
    target: str,
    out_path: "str | Path",
    *,
    repo_dir: "str | Path | None" = None,
    user_dir: "str | Path | None" = None,
    overwrite: bool = False,
) -> "dict[str, Any]":
    """Export one machine to MACHINE.md at ``out_path``.

    Resolution mirrors ``run_factory``: a stored factory entry first, a
    live run's canonical machine second, then the library machine (repo
    directory first, user second). Library machines copy their file
    verbatim so the shared documentation travels with the spec; entry and
    run specs render byte-pretty.
    """
    executor = default_factory_executor()
    harness = executor._resolve_harness()
    entry = harness.get("factory", target)
    if entry is not None:
        arguments = entry.arguments if isinstance(entry.arguments, dict) else {}
        spec = arguments.get("machine")
        if spec is None:
            spec = arguments.get("dag")
        if spec is None:
            raise ValueError(f"factory entry {target!r} carries no machine or dag spec")
        errors = machine_name_errors(target)
        if errors:
            raise ValueError(
                "; ".join(errors + [f"the stored entry id {target!r} cannot become a machine name"])
            )
        description = _single_line(entry.content) or _single_line(entry.title)
        return export_factory_spec(
            spec, out_path, name=target, description=description, overwrite=overwrite
        )
    run = executor._runs.get(target)
    if run is not None and run.machine:
        errors = machine_name_errors(run.spec_id)
        if errors:
            raise ValueError(
                "; ".join(errors + [f"the run's spec id {run.spec_id!r} cannot become a machine name"])
            )
        description = _single_line(run.name) or f"factory run {run.run_id}"
        return export_factory_spec(
            run.machine, out_path, name=run.spec_id, description=description, overwrite=overwrite
        )
    return export_library_machine(
        target, out_path, repo_dir=repo_dir, user_dir=user_dir, overwrite=overwrite
    )


def cli_dispatch(payload: Any) -> "dict[str, Any]":
    """JSON facade for the ``beehive factory`` subcommands.

    The CLI resolves the kernel Python, feeds one JSON payload on stdin,
    and reads one JSON result from stdout: ``{"ok": true, ...}`` or
    ``{"ok": false, "errors": [...]}``. Every error surfaces as data, so
    the exact validator sentences reach the command's output verbatim.
    The payload carries only what the user typed (an op, a path, a name,
    an out target); this process resolves every library directory itself,
    so the kernel is the single resolution contract for list, import, and
    export alike — a fresh CLI process has no session state (stored
    entries, live runs), so export resolves the library only.
    """
    if not isinstance(payload, dict):
        return {"ok": False, "errors": ["factory cli payload must be a JSON object"]}
    op = payload.get("op")
    if op == "list":
        machines, warnings = _scan_machine_library()
        return {"ok": True, "machines": machines, "warnings": warnings}
    if op == "import":
        if not isinstance(payload.get("path"), str) or not payload["path"]:
            return {"ok": False, "errors": ["factory import requires a `path` string"]}
        try:
            result = import_machine(payload["path"])
        except (ValueError, OSError) as error:
            return {"ok": False, "errors": [str(error)]}
        return {"ok": True, **result}
    if op == "export":
        if not isinstance(payload.get("name"), str) or not payload["name"]:
            return {"ok": False, "errors": ["factory export requires a `name` string"]}
        if not isinstance(payload.get("out"), str) or not payload["out"]:
            return {"ok": False, "errors": ["factory export requires an `out` string"]}
        try:
            result = export_library_machine(payload["name"], payload["out"])
        except (ValueError, OSError) as error:
            return {"ok": False, "errors": [str(error)]}
        return {"ok": True, **result}
    return {
        "ok": False,
        "errors": [f"unknown factory cli op {op!r} (expected 'list', 'import' or 'export')"],
    }
