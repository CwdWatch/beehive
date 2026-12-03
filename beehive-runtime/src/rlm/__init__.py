"""Tiny rlm-compatible kernel shim for Beehive."""

from __future__ import annotations

import sys
import types
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Any

from .bash import BashHandle, BashResult, BashSnapshot, bash, persistent_shells, _set_completion_notices_wired
from .factory import (
    FACTORY_HELP,
    graph_factory,
    resume_factory,
    run_factory,
    status_factory,
    stop_factory,
    watch_factory,
)
from .harness import HarnessEntry, HarnessScope, HarnessState, RefinementEvent, get_harness_state

_NOT_CALLABLE_MESSAGE = "'rlm' is not callable; spawn a child with: handle = await rlm.spawn('sub-task', name='worker')"
_RENAMED_RUN_MESSAGE = "rlm.run was renamed; spawn a child with: handle = await rlm.spawn('sub-task', name='worker')"


@dataclass(frozen=True)
class RLMSpawnHandle:
    rlm_child_id: str
    name: str
    session_dir: Path
    model: str


@dataclass(frozen=True)
class RLMCreateSessionHandle:
    active_session_id: str
    session_id: str
    name: str
    session_file: Path
    model: str


@dataclass(frozen=True)
class RLMModel:
    provider: str
    id: str
    name: str
    selector: str


@dataclass(frozen=True)
class RLMSubagentActivity:
    kind: str
    tool_name: str | None = None


@dataclass(frozen=True)
class RLMSubagent:
    """One direct child row: `status` is `running` | `completed` | `error` |
    `cancelled` (a cancelled child keeps its status verbatim in the
    registry row, the TS-era semantics)."""

    rlm_child_id: str
    active_session_id: str | None
    session_id: str | None
    session_name: str
    session_dir: Path
    status: str
    activity: RLMSubagentActivity | None = None
    tool_use_count: int | None = None
    duration_ms: int | None = None
    answer_preview: str | None = None
    replied_since_task: bool | None = None
    progress_note: str | None = None
    label: str | None = None
    last_activity_at: float | None = None
    activity_stale_ms: float | None = None


class RLMSubagentRoster(list[RLMSubagent]):
    """A full child registry with a compact default REPL rendering."""

    def __init__(self, entries: list[RLMSubagent], *, full: bool = False) -> None:
        super().__init__(entries)
        self._full = full

    def __repr__(self) -> str:
        if self._full:
            return list.__repr__(self)

        lines = ["Subagents:"]
        visible = False
        for entry in self:
            if entry.status not in {"running", "error"}:
                continue
            visible = True
            details = [f"{entry.status} {entry.session_name} [{entry.rlm_child_id}]"]
            if entry.activity is not None:
                activity = entry.activity.kind
                if entry.activity.tool_name is not None:
                    activity += f":{entry.activity.tool_name}"
                details.append(f"activity={activity}")
            if entry.duration_ms is not None:
                details.append(f"duration_ms={entry.duration_ms}")
            if entry.tool_use_count is not None:
                details.append(f"tool_uses={entry.tool_use_count}")
            lines.append("  " + " ".join(details))

        for status in ("completed", "cancelled"):
            count = sum(entry.status == status for entry in self)
            if count:
                lines.append(f"  {status}: {count}")
                visible = True
        if not visible:
            lines.append("  (none)")
        return "\n".join(lines)

    __str__ = __repr__


@dataclass(frozen=True)
class RLMProgressNoteResult:
    accepted: bool
    retry_after_ms: int | None = None


@dataclass(frozen=True)
class RLMMessage:
    """One message of this session's transcript, from `rlm.session.messages()`.

    `index` is the message's position among the messages the same `role` filter
    keeps. `raw` is the stored message (tool calls, thinking, tool-result details).
    """

    index: int
    id: str
    role: str
    text: str
    timestamp: int | None
    raw: dict[str, Any]


@dataclass(frozen=True)
class RLMChildResult:
    """Terminal or in-progress state of one direct child, from `collect()`.

    `answer_text` is the child's full final answer (the settle-binding
    lane, host-bounded); `answer_preview` is the compact roster preview.
    """

    rlm_child_id: str
    session_name: str | None
    session_dir: Path | None
    status: str
    settled: bool
    answer_preview: str | None
    answer_text: str | None = None
    error: str | None = None
    duration_ms: int | None = None
    tool_use_count: int | None = None
    replied_since_task: bool | None = None


@dataclass(frozen=True)
class RLMInboxMessage:
    """One machine-generated notice waiting in the session inbox.

    `inbox_class` is `bash-done`, `factory-progress`, `agent-message`,
    `child-exited`, `child-failed`, or `heartbeat`; `arrived_at_ms` is
    the epoch-ms arrival time; `sender` is the command for a bash
    completion, the run id for a factory milestone, the agent name for
    an agent message, the child's session name for a child lifecycle
    notice, or the job id for a heartbeat fire; `meta` carries the
    notice's metadata (pid/command/exitCode/exitClass, the run's
    fields, the message id, sender, family relationship and sender-selected
    priority, the child's status and ids, or the fired heartbeat's job fields).
    """

    id: str
    inbox_class: str
    arrived_at_ms: int
    sender: str | None
    text: str
    meta: dict[str, Any]

    def __repr__(self) -> str:
        # Printing a read must show every message: a bash completion's
        # command already sits in `text`, so `sender` and `meta` repeat it.
        if self.inbox_class == "agent-message":
            return f"<{self.id} agent-message from {self.sender}: {self.text}>"
        return f"<{self.id} {self.inbox_class}: {self.text[:300]}>"


@dataclass(frozen=True)
class RLMInboxCount:
    """The inbox snapshot `count()` returns: the waiting count, the oldest
    arrival time, and the per-class breakdown."""

    count: int
    oldest_arrived_at_ms: int | None
    classes: dict[str, int]


def _spawn_handle_from_payload(payload: Any) -> RLMSpawnHandle:
    if not isinstance(payload, dict):
        raise RuntimeError("rlm.spawn returned an invalid spawn handle")
    child_id = payload.get("rlm_child_id")
    name = payload.get("name")
    session_dir = payload.get("session_dir")
    model = payload.get("model")
    if not all(isinstance(value, str) and value for value in (child_id, name, session_dir, model)):
        raise RuntimeError("rlm.spawn returned an invalid spawn handle")
    return RLMSpawnHandle(
        rlm_child_id=child_id,
        name=name,
        session_dir=Path(session_dir),
        model=model,
    )


def _create_session_handle_from_payload(payload: Any) -> RLMCreateSessionHandle:
    if not isinstance(payload, dict):
        raise RuntimeError("rlm.create_session returned an invalid payload")
    active_session_id = payload.get("active_session_id")
    session_id = payload.get("session_id")
    name = payload.get("name")
    session_file = payload.get("session_file")
    model = payload.get("model")
    if not all(isinstance(value, str) and value for value in (active_session_id, session_id, name, session_file, model)):
        raise RuntimeError("rlm.create_session returned an invalid payload structure")
    return RLMCreateSessionHandle(
        active_session_id=active_session_id,
        session_id=session_id,
        name=name,
        session_file=Path(session_file),
        model=model,
    )


def _parse_host_reply(request_type: str, reply: dict[str, Any]) -> dict[str, Any]:
    status = reply.get("status")
    if status == "ok":
        return reply["result"]
    if status == "error":
        raise RuntimeError(str(reply.get("error") or f"host request {request_type} failed"))
    raise RuntimeError(f"host request {request_type} returned unexpected status: {status!r}")


async def host_request(request_type: str, payload: dict[str, Any] | None = None) -> dict[str, Any]:
    """Send a typed request to the Beehive host and await its reply.

    This is the kernel side of the generic host bridge: Python skills call
    ``await host_request("<type>", {...})`` and the TypeScript host dispatches
    on the type. Raises RuntimeError when the host reports an error or when no
    handler for the type is registered in this session.
    """
    if not isinstance(request_type, str) or not request_type:
        raise TypeError("request_type must be a non-empty str")
    if payload is not None and not isinstance(payload, dict):
        raise TypeError(f"payload must be a dict or None, got {type(payload).__name__}")
    from . import repl

    # request_type goes last so a payload "type" key cannot reroute the request.
    reply = await repl.host_request({**(payload or {}), "type": request_type})
    return _parse_host_reply(request_type, reply)


def emit(data: dict[str, Any]) -> None:
    """Ship one display event (dict of MIME type -> JSON payload) to the host."""
    from . import repl

    repl.emit(data)


def release(target: str | list[str] | tuple[str, ...] = "last", *, batches: int = 1) -> None:
    """Omit output from model requests, never the saved transcript. Applied on cell success.

    "current" hides this cell's own output before its first send. "tail" trims up
    to `batches` complete tool exchanges from the end of the previous input.
    "last" (the default), a list of tool call IDs, and "all" hide prior result
    bodies only. Except with "current", this cell can print a checkpoint.
    """
    from .repl import request_output_release

    request_output_release(target, batches)


def context_note(text: str) -> None:
    """Replace the short note at the tail of this session's model context.

    Save exact file paths, variable names, or expressions before releasing
    tool output. Use "" to clear. Applies only when the foreground cell
    succeeds. The note survives tool releases, but is not long-term memory.
    """
    from .repl import request_context_note

    request_context_note(text)


async def end_turn() -> dict[str, Any]:
    """End the turn: the sanctioned terminal programmatic call.

    The host marks the cell executing when the request arrives (a detached
    task's call attributes to that cell, not the task), the cell's tool
    result confirms the turn ended, and no further assistant response is
    streamed for the run. Other tool calls in the same message still
    execute first; the turn ends when the batch's end-turn call finishes
    Ok (one is enough). The turn returns to the user while background work
    keeps running: the remaining jobs keep running and their completion
    notices collect the results. Raises where the host does not support
    the call (a foreign harness): it never silently no-ops.
    """
    return await host_request("rlm.end_turn", {})


async def spawn(
    prompt: str,
    *,
    name: str,
    model: str | None = None,
    thinking: str | None = None,
    cwd: str | None = None,
) -> RLMSpawnHandle:
    """Spawn a recursive Beehive child and return once its task is admitted.

    ``name`` is required and must be unique among siblings.
    ``model`` selects a child with an exact ``provider/model`` selector. Use
    ``find_models`` for the choices available to this session's children.
    The session's configured sub-agent effort takes precedence over ``thinking``.
    Without an override, omitted ``thinking`` inherits the parent level.
    ``cwd`` starts the child in that directory (relative to the session cwd); defaults
    to the session cwd.
    """
    return await _spawn(prompt, name=name, model=model, thinking=thinking, cwd=cwd)


async def _spawn(
    prompt: str,
    *,
    name: str,
    model: str | None = None,
    thinking: str | None = None,
    cwd: str | None = None,
    factory: dict[str, str] | None = None,
) -> RLMSpawnHandle:
    """``spawn`` plus the factory executor's run tag (``{runId, specId,
    stateId}``), which the host records on the child's ledger spawn edge."""
    if not isinstance(prompt, str):
        raise TypeError(f"prompt must be str, got {type(prompt).__name__}")
    kwargs: dict[str, Any] = {"name": name}
    if model is not None:
        kwargs["model"] = model
    if thinking is not None:
        kwargs["thinking"] = thinking
    if cwd is not None:
        kwargs["cwd"] = cwd
    if factory is not None:
        kwargs["factory"] = factory
    # Wire type stays "rlm.run" so kernels and hosts of different versions stay compatible.
    payload = await host_request("rlm.run", {"prompt": prompt, "kwargs": kwargs})
    return _spawn_handle_from_payload(payload)


def _model_from_payload(payload: Any) -> RLMModel:
    if not isinstance(payload, dict):
        raise RuntimeError("rlm.find_models returned an invalid model entry")
    provider = payload.get("provider")
    model_id = payload.get("id")
    name = payload.get("name")
    selector = payload.get("selector")
    if not all(isinstance(value, str) and value for value in (provider, model_id, name, selector)):
        raise RuntimeError("rlm.find_models returned an invalid model entry")
    return RLMModel(provider=provider, id=model_id, name=name, selector=selector)


async def create_session(
    prompt: str,
    name: str | None = None,
    model: str | None = None,
    thinking: str | None = None,
    cwd: str | None = None,
) -> RLMCreateSessionHandle:
    """Create and prompt a resident depth-0 daemon session.

    Only daemon-backed depth-0 sessions support this operation. The optional
    arguments set the session name, model, thinking level, and working directory.
    """
    if not isinstance(prompt, str):
        raise TypeError(f"prompt must be str, got {type(prompt).__name__}")
    kwargs: dict[str, Any] = {}
    if name is not None:
        kwargs["name"] = name
    if model is not None:
        kwargs["model"] = model
    if thinking is not None:
        kwargs["thinking"] = thinking
    if cwd is not None:
        kwargs["cwd"] = cwd
    payload = await host_request("rlm.create_session", {"prompt": prompt, "kwargs": kwargs})
    return _create_session_handle_from_payload(payload)


async def find_models(query: str = "", limit: int = 8) -> list[RLMModel]:
    """Search credential-backed models eligible for this session's sub-agents."""
    if not isinstance(query, str):
        raise TypeError(f"query must be str, got {type(query).__name__}")
    if not isinstance(limit, int):
        raise TypeError(f"limit must be int, got {type(limit).__name__}")
    payload = await host_request("rlm.find_models", {"query": query, "limit": limit})
    models = payload.get("models")
    if not isinstance(models, list):
        raise RuntimeError("rlm.find_models returned an invalid models list")
    return [_model_from_payload(model) for model in models]


def _optional_str_field(payload: dict[str, Any], field: str, operation: str) -> str | None:
    value = payload.get(field)
    if value is None:
        return None
    if not isinstance(value, str):
        raise RuntimeError(f"{operation} entry has invalid {field}")
    return value


def _optional_int_field(payload: dict[str, Any], field: str, operation: str) -> int | None:
    value = payload.get(field)
    if value is None:
        return None
    if not isinstance(value, int) or isinstance(value, bool):
        raise RuntimeError(f"{operation} entry has invalid {field}")
    return value


def _optional_bool_field(payload: dict[str, Any], field: str, operation: str) -> bool | None:
    value = payload.get(field)
    if value is None:
        return None
    if not isinstance(value, bool):
        raise RuntimeError(f"{operation} entry has invalid {field}")
    return value


def _optional_activity_field(payload: dict[str, Any], operation: str) -> RLMSubagentActivity | None:
    value = payload.get("activity")
    if value is None:
        return None
    if not isinstance(value, dict):
        raise RuntimeError(f"{operation} entry has invalid activity")
    kind = value.get("kind")
    if kind not in {"waiting", "writing", "executing"}:
        raise RuntimeError(f"{operation} entry has invalid activity kind")
    tool_name = value.get("tool_name")
    if tool_name is not None and not isinstance(tool_name, str):
        raise RuntimeError(f"{operation} entry has invalid activity tool_name")
    return RLMSubagentActivity(kind=kind, tool_name=tool_name)


def _subagent_from_payload(payload: Any, operation: str = "rlm.list_subagents") -> RLMSubagent:
    if not isinstance(payload, dict):
        raise RuntimeError(f"{operation} returned an invalid subagent entry")
    child_id = payload.get("rlm_child_id")
    active_session_id = payload.get("active_session_id")
    session_id = payload.get("session_id")
    session_name = payload.get("session_name")
    session_dir = payload.get("session_dir")
    status = payload.get("status")
    if not isinstance(child_id, str) or not child_id:
        raise RuntimeError(f"{operation} entry is missing rlm_child_id")
    if active_session_id is not None and not isinstance(active_session_id, str):
        raise RuntimeError(f"{operation} entry has invalid active_session_id")
    if session_id is not None and not isinstance(session_id, str):
        raise RuntimeError(f"{operation} entry has invalid session_id")
    if not isinstance(session_name, str) or not session_name:
        raise RuntimeError(f"{operation} entry is missing session_name")
    if not isinstance(session_dir, str) or not session_dir:
        raise RuntimeError(f"{operation} entry is missing session_dir")
    if status not in {"running", "completed", "error", "cancelled"}:
        raise RuntimeError(f"{operation} entry has invalid status")
    return RLMSubagent(
        rlm_child_id=child_id,
        active_session_id=active_session_id,
        session_id=session_id,
        session_name=session_name,
        session_dir=Path(session_dir),
        status=status,
        activity=_optional_activity_field(payload, operation),
        tool_use_count=_optional_int_field(payload, "tool_use_count", operation),
        duration_ms=_optional_int_field(payload, "duration_ms", operation),
        answer_preview=_optional_str_field(payload, "answer_preview", operation),
        replied_since_task=_optional_bool_field(payload, "replied_since_task", operation),
        progress_note=_optional_str_field(payload, "progress_note", operation),
        label=_optional_str_field(payload, "label", operation),
        last_activity_at=_optional_int_field(payload, "last_activity_at", operation),
        activity_stale_ms=_optional_int_field(payload, "activity_stale_ms", operation),
    )


async def list_subagents(*, full: bool = False) -> RLMSubagentRoster:
    """List direct RLM children retained by the current parent session.

    The returned object is a normal list for indexing and iteration. Its
    default rendering shows rows for ``running`` and ``error`` children and
    counts ``completed`` and ``cancelled`` children. Pass ``full=True`` to
    render every row with all fields.
    """
    if not isinstance(full, bool):
        raise TypeError(f"full must be bool, got {type(full).__name__}")
    payload = await host_request("rlm.list_subagents")
    entries = payload.get("subagents")
    if not isinstance(entries, list):
        raise RuntimeError("rlm.list_subagents returned an invalid subagents registry")
    return RLMSubagentRoster([_subagent_from_payload(entry) for entry in entries], full=full)


def _collect_target_selector(target: Any, what: str = "collect target") -> str:
    """Normalize a child selector: spawn handle, subagent row, or a name/id string."""
    if isinstance(target, RLMSpawnHandle):
        return target.rlm_child_id
    if isinstance(target, RLMSubagent):
        return target.rlm_child_id
    if isinstance(target, str) and target.strip():
        return target.strip()
    raise TypeError(
        f"{what} must be RLMSpawnHandle, RLMSubagent, or non-empty str, got {type(target).__name__}"
    )


def _child_result_from_payload(payload: Any) -> RLMChildResult:
    if not isinstance(payload, dict):
        raise RuntimeError("rlm.collect returned an invalid result entry")
    child_id = payload.get("rlm_child_id")
    if not isinstance(child_id, str) or not child_id:
        raise RuntimeError("rlm.collect entry is missing rlm_child_id")
    status = payload.get("status")
    if status not in {"queued", "running", "done", "error", "cancelled"}:
        raise RuntimeError("rlm.collect entry has invalid status")
    settled = payload.get("settled")
    if not isinstance(settled, bool):
        raise RuntimeError("rlm.collect entry has invalid settled flag")

    def _optional_str(field: str) -> str | None:
        value = payload.get(field)
        if value is None:
            return None
        if not isinstance(value, str):
            raise RuntimeError(f"rlm.collect entry has invalid {field}")
        return value

    def _optional_int(field: str) -> int | None:
        value = payload.get(field)
        if value is None:
            return None
        if not isinstance(value, int) or isinstance(value, bool):
            raise RuntimeError(f"rlm.collect entry has invalid {field}")
        return value

    session_dir = _optional_str("session_dir")
    replied = payload.get("replied_since_task")
    if replied is not None and not isinstance(replied, bool):
        raise RuntimeError("rlm.collect entry has invalid replied_since_task")
    return RLMChildResult(
        rlm_child_id=child_id,
        session_name=_optional_str("session_name"),
        session_dir=Path(session_dir) if session_dir else None,
        status=status,
        settled=settled,
        answer_preview=_optional_str("answer_preview"),
        answer_text=_optional_str("answer_text"),
        error=_optional_str("error"),
        duration_ms=_optional_int("duration_ms"),
        tool_use_count=_optional_int("tool_use_count"),
        replied_since_task=replied,
    )


async def collect(
    targets: Any = None,
    *,
    timeout_ms: int = 0,
) -> list[RLMChildResult]:
    """Collect typed results from direct RLM children.

    ``targets`` selects children: spawn handles, subagent rows, name strings,
    or a list mixing all three. ``None`` (or an empty list) selects every
    direct child that is not being deleted.

    ``timeout_ms`` bounds the wait for the selected children to settle:
    0 returns a non-blocking snapshot immediately; a positive value blocks
    only this kernel call until the runs settle or the timeout elapses —
    a timeout returns current snapshots, never an error, and the parent
    session is never steered. Completed children keep their result until
    deleted, so a later ``collect`` re-reads them without waiting.
    """
    if not isinstance(timeout_ms, int) or isinstance(timeout_ms, bool) or timeout_ms < 0:
        raise TypeError("timeout_ms must be a non-negative int")
    if targets is None:
        selectors: list[str] = []
    elif isinstance(targets, (RLMSpawnHandle, RLMSubagent, str)):
        selectors = [_collect_target_selector(targets)]
    elif isinstance(targets, (list, tuple)):
        selectors = [_collect_target_selector(target) for target in targets]
    else:
        raise TypeError(
            f"targets must be None, a target, or a list of targets, got {type(targets).__name__}"
        )
    payload = await host_request("rlm.collect", {"targets": selectors, "timeout_ms": timeout_ms})
    results = payload.get("results")
    if not isinstance(results, list):
        raise RuntimeError("rlm.collect returned an invalid results list")
    return [_child_result_from_payload(entry) for entry in results]


RLM_PROGRESS_NOTE_MAX_LENGTH = 512


async def progress_note(message: str) -> RLMProgressNoteResult:
    """Report brief in-flight progress to the parent orchestrator.

    The note (at most 512 UTF-16 code units, about one per 10 seconds) reaches the
    parent's child snapshots and roster entries without steering the parent
    or requiring an explicit reply. A throttled note returns
    ``accepted=False`` with a ``retry_after_ms`` hint instead of raising.
    """
    if not isinstance(message, str):
        raise TypeError(f"message must be str, got {type(message).__name__}")
    stripped = message.strip()
    if not stripped:
        raise ValueError("message must not be empty")
    # The host measures message.length in UTF-16 code units, so 512 astral
    # characters are 1024 units there and would fail its check after Python
    # accepted them. Measure the stripped message the same way; surrogatepass
    # counts a lone surrogate as one unit, matching the host's length.
    if len(stripped.encode("utf-16-le", "surrogatepass")) // 2 > RLM_PROGRESS_NOTE_MAX_LENGTH:
        raise ValueError(f"message must be at most {RLM_PROGRESS_NOTE_MAX_LENGTH} characters")
    payload = await host_request("rlm.progress.note", {"message": stripped})
    accepted = payload.get("accepted")
    if not isinstance(accepted, bool):
        raise RuntimeError("rlm.progress.note returned an invalid accepted flag")
    retry_after_ms = payload.get("retry_after_ms")
    if retry_after_ms is not None and (not isinstance(retry_after_ms, int) or isinstance(retry_after_ms, bool)):
        raise RuntimeError("rlm.progress.note returned an invalid retry_after_ms")
    return RLMProgressNoteResult(accepted=accepted, retry_after_ms=retry_after_ms)


def _inbox_message_from_payload(payload: Any) -> RLMInboxMessage:
    if not isinstance(payload, dict):
        raise RuntimeError("rlm.inbox.read returned an invalid message entry")
    message_id = payload.get("id")
    inbox_class = payload.get("class")
    arrived_at_ms = payload.get("arrivedAtMs")
    text = payload.get("text")
    if not isinstance(message_id, str) or not message_id:
        raise RuntimeError("rlm.inbox.read entry is missing id")
    if not isinstance(inbox_class, str) or not inbox_class:
        raise RuntimeError("rlm.inbox.read entry has invalid class")
    if not isinstance(arrived_at_ms, int) or isinstance(arrived_at_ms, bool):
        raise RuntimeError("rlm.inbox.read entry has invalid arrivedAtMs")
    if not isinstance(text, str):
        raise RuntimeError("rlm.inbox.read entry has invalid text")
    sender = payload.get("sender")
    if sender is not None and not isinstance(sender, str):
        raise RuntimeError("rlm.inbox.read entry has invalid sender")
    meta = payload.get("meta")
    if not isinstance(meta, dict):
        raise RuntimeError("rlm.inbox.read entry has invalid meta")
    return RLMInboxMessage(
        id=message_id,
        inbox_class=inbox_class,
        arrived_at_ms=arrived_at_ms,
        sender=sender,
        text=text,
        meta=meta,
    )


async def inbox_read(
    sender: str | None = None,
    inbox_class: str | None = None,
    since_ms: int | None = None,
    before_ms: int | None = None,
) -> list[RLMInboxMessage]:
    """Read and drain the session inbox: the waiting machine-generated
    notices (bash completions, factory milestones, agent messages,
    child lifecycle terminals, heartbeat fires) return with their arrival
    time, agent messages first and otherwise in arrival order, and the inbox
    empties.

    Every argument narrows the read (ANDed); no argument drains
    everything. ``sender`` matches exactly (a command, a run id, an
    agent name, a child's session name, or a heartbeat job id);
    ``inbox_class`` matches the message class (``bash-done``,
    ``factory-progress``, ``agent-message``, ``child-exited``,
    ``child-failed``, ``heartbeat``); ``since_ms`` is the inclusive
    arrival lower bound and ``before_ms`` the exclusive upper bound
    (epoch milliseconds). Only the matching messages leave the inbox.

    Machine notices accumulate in the daemon-owned inbox instead of
    steering their full rows; a short steering notice announces their
    arrival, and this call is how the agent reads them.
    """
    if sender is not None and (not isinstance(sender, str) or not sender):
        raise TypeError("sender must be a non-empty str or None")
    if inbox_class is not None and (not isinstance(inbox_class, str) or not inbox_class):
        raise TypeError("inbox_class must be a non-empty str or None")
    if since_ms is not None and (not isinstance(since_ms, int) or isinstance(since_ms, bool)):
        raise TypeError("since_ms must be an int or None")
    if before_ms is not None and (not isinstance(before_ms, int) or isinstance(before_ms, bool)):
        raise TypeError("before_ms must be an int or None")
    filter_payload: dict[str, Any] = {}
    if sender is not None:
        filter_payload["sender"] = sender
    if inbox_class is not None:
        filter_payload["class"] = inbox_class
    if since_ms is not None:
        filter_payload["sinceMs"] = since_ms
    if before_ms is not None:
        filter_payload["beforeMs"] = before_ms
    payload = await host_request("rlm.inbox.read", filter_payload)
    messages = payload.get("messages")
    if not isinstance(messages, list):
        raise RuntimeError("rlm.inbox.read returned an invalid messages list")
    read = [_inbox_message_from_payload(entry) for entry in messages]
    # Agent messages lead (arrival order within each group): a burst of
    # machine notices must not bury another agent's instructions.
    return sorted(read, key=lambda message: message.inbox_class != "agent-message")


async def inbox_count() -> RLMInboxCount:
    """Count the session inbox's waiting messages without draining them:
    the total, the oldest arrival's epoch-ms time, and the per-class
    breakdown (`bash-done`, `factory-progress`, ...)."""
    payload = await host_request("rlm.inbox.count")
    count = payload.get("count")
    if not isinstance(count, int) or isinstance(count, bool):
        raise RuntimeError("rlm.inbox.count returned an invalid count")
    oldest_arrived_at_ms = payload.get("oldestArrivedAtMs")
    if oldest_arrived_at_ms is not None and (
        not isinstance(oldest_arrived_at_ms, int) or isinstance(oldest_arrived_at_ms, bool)
    ):
        raise RuntimeError("rlm.inbox.count returned an invalid oldestArrivedAtMs")
    classes = payload.get("classes")
    if not isinstance(classes, dict) or not all(
        isinstance(value, int) and not isinstance(value, bool) for value in classes.values()
    ):
        raise RuntimeError("rlm.inbox.count returned an invalid classes breakdown")
    return RLMInboxCount(
        count=count,
        oldest_arrived_at_ms=oldest_arrived_at_ms,
        classes=classes,
    )


async def delete_subagent(target: str | RLMSubagent | RLMSpawnHandle) -> RLMSubagent:
    """Delete one running or retained direct child from the current parent session.

    ``target`` selects the child: the spawn handle returned by ``rlm.spawn``, a
    subagent row from ``list_subagents()``, or a child id/session name string.
    """
    if isinstance(target, RLMSpawnHandle):
        selector = target.rlm_child_id
    elif isinstance(target, RLMSubagent):
        selector = target.rlm_child_id
    elif isinstance(target, str):
        selector = target.strip()
        if not selector:
            raise ValueError("target must not be empty")
    else:
        raise TypeError(
            f"target must be RLMSpawnHandle, RLMSubagent, or str, got {type(target).__name__}"
        )
    payload = await host_request("rlm.delete_subagent", {"target": selector})
    return _subagent_from_payload(payload.get("subagent"), "rlm.delete_subagent")


async def rename(new_name: str, *, session_id: str | RLMSpawnHandle | RLMSubagent | None = None) -> str:
    """Rename this session or one of its direct children.

    Omitting ``session_id`` renames the current session. A spawn handle, a
    ``list_subagents()`` row, or a session id string renames a direct child;
    child names are rejected. Names follow spawn rules, must be unique among
    siblings, and the renamed session sees a transcript notice.
    """
    if not isinstance(new_name, str):
        raise TypeError(f"new_name must be str, got {type(new_name).__name__}")
    payload: dict[str, Any] = {"name": new_name}
    if session_id is not None:
        payload["session_id"] = _collect_target_selector(session_id, "session_id")
    reply = await host_request("rlm.rename", payload)
    name = reply.get("name")
    if not isinstance(name, str):
        raise RuntimeError("rlm.rename returned an invalid name")
    return name


class _HarnessProxy:
    """Resolve the harness state against the current environment on every access.

    Session env vars may be applied after import, so a state bound at import
    time could freeze an env-less resolution. Resolution must never raise (a
    failure inside the kernel namespace would take down the kernel). When the
    local store is genuinely unconfigured (no session env, e.g. --no-session)
    reads see an empty view but local writes raise instructively instead of
    vanishing on kernel exit; any other resolution failure degrades to a shared
    in-memory store until local resolution starts succeeding.
    """

    _fallback: HarnessState | None = None
    _unpersisted: HarnessState | None = None

    def _resolve(self) -> HarnessState:
        try:
            return get_harness_state()
        except RuntimeError as exc:
            if "Local harness state requires" in str(exc):
                if _HarnessProxy._unpersisted is None:
                    _HarnessProxy._unpersisted = HarnessState(
                        in_memory=True,
                        local_write_error=(
                            f"{exc} This session has no persistent local harness store; "
                            "pass global_=True or group_=True to persist across sessions."
                        ),
                    )
                return _HarnessProxy._unpersisted
            return self._degraded()
        except Exception:  # pragma: no cover - harness access must never raise
            return self._degraded()

    @staticmethod
    def _degraded() -> HarnessState:
        if _HarnessProxy._fallback is None:
            _HarnessProxy._fallback = HarnessState(in_memory=True)
        return _HarnessProxy._fallback

    def __getattr__(self, name: str) -> Any:
        return getattr(self._resolve(), name)

    def __dir__(self) -> list[str]:
        return sorted({*super().__dir__(), *(name for name in dir(self._resolve()) if not name.startswith("_"))})

    def __repr__(self) -> str:
        return repr(self._resolve())


_harness_state = _HarnessProxy()


class _WorkflowNamespace:
    """Named workflows available to this daemon session."""

    async def list(self) -> list[str]:
        reply = await host_request("rlm.workflows.list")
        names = reply.get("names")
        if not isinstance(names, list) or not all(isinstance(n, str) for n in names):
            raise RuntimeError("Invalid workflow listing from host")
        return names

    async def describe(self, name: str) -> dict[str, Any]:
        """Read the effective definition, including the prompt and both field schemas."""
        return await host_request("rlm.workflows.describe", {"name": name})

    async def create(self, name: str, definition: dict[str, Any]) -> None:
        """Create a new project definition; never replace an existing workflow."""
        await host_request("rlm.workflows.create", {"name": name, "definition": definition})

    async def run(
        self,
        name: str,
        input: dict[str, Any],
        *,
        session: str | None = None,
        interrupt: bool = False,
        continue_turn: bool = False,
        wait: bool = True,
    ) -> dict[str, Any]:
        """Run locally or on another session.

        Targeted runs can interrupt the active turn, queue a continuation after
        a successful rewrite, and wait for the validated workflow output.
        With ``wait=False``, return the run receipt (including ``runId``).
        """
        payload: dict[str, Any] = {
            "name": name,
            "input": input,
            "interrupt": interrupt,
            "continueTurn": continue_turn,
            "wait": wait,
        }
        if session is not None:
            payload["targetSession"] = session
        reply = await host_request("rlm.workflows.run", payload)
        output = reply.get("output")
        if not isinstance(output, dict):
            raise RuntimeError("Workflow host returned no JSON output object")
        return output

    async def status(self, run_id: str, *, session: str) -> dict[str, Any]:
        """Return a targeted workflow run's queued/running/completed/failed state."""
        reply = await host_request(
            "rlm.workflows.status",
            {"runId": run_id, "targetSession": session},
        )
        if not isinstance(reply, dict):
            raise RuntimeError("Workflow host returned no run status")
        return reply


class _RLMInboxNamespace:
    """The session inbox of machine-generated notices:
    ``await rlm.inbox.read()`` drains and returns the waiting messages
    (optionally narrowed by sender, inbox_class, and arrival window);
    ``await rlm.inbox.count()`` counts them without draining.
    """

    async def read(
        self,
        sender: str | None = None,
        inbox_class: str | None = None,
        since_ms: int | None = None,
        before_ms: int | None = None,
    ) -> list[RLMInboxMessage]:
        return await inbox_read(
            sender=sender,
            inbox_class=inbox_class,
            since_ms=since_ms,
            before_ms=before_ms,
        )

    async def count(self) -> RLMInboxCount:
        return await inbox_count()


class _RLMFactoryNamespace:
    """Run stored state-machine factories: rlm.factory.run/status/stop/resume,
    plus graph/watch for live monitoring.

    ``run('<spec_id>')`` validates a stored factory entry (machine form, or
    dag sugar that compiles to one), enters the entry states up to the
    spec's max_parallel, and returns immediately; a kernel asyncio task
    continues the run (nonblocking control loop). Runs live in kernel
    memory only; children stay supervisor-owned. Every call is async, so
    always await it: ``await rlm.factory.run('<id>')``.

    When no stored entry carries the id, ``run`` falls back to the machine
    library: the bundled seeds ship inside the runtime (the personal
    library lives under the agent dir), and the template runs directly
    without creating a harness entry:
    ``await rlm.factory.run('review-sweep')``.
    ``beehive factory list | import | export`` manages the library (a
    broken machine names its exact errors; a missing one lists what the
    library has).

    ``graph()`` returns the machine structure fused with live runtime state
    (``status()``'s data plus the static graph): pass a live run id for one
    run's snapshot, a stored spec id for the static structure, or nothing
    for every live run. ``watch('<run_id>', timeout)`` blocks until the
    run's state/instance shape changes or the timeout elapses (bounded),
    then returns the same snapshot with ``changed`` — an agent can stream
    progress and drive orchestration programmatically, and the emitted
    graph model renders as ASCII or genuine Mermaid from one shape.

    The factory is opt-in: while the ``factory.enabled`` setting is off (the
    default; the user turns it on in ``/settings``), every call above
    refuses with one clean message and only ``help()`` answers, so the
    guide stays readable before opting in.

    ``help()`` returns the full embedded authoring reference and API guide
    (states, ports, guards, joins, foreach, budgets, the machine library,
    and the API with worked examples): ``rlm.factory.help()``.
    """

    async def run(self, spec_id: str, *, name: str | None = None) -> dict[str, Any]:
        return await run_factory(spec_id, name=name)

    async def status(self, run_id: str) -> dict[str, Any]:
        return await status_factory(run_id)

    async def stop(self, run_id: str) -> dict[str, Any]:
        return await stop_factory(run_id)

    async def resume(self, run_id: str) -> dict[str, Any]:
        return await resume_factory(run_id)

    async def graph(self, ref: str | None = None) -> dict[str, Any]:
        return graph_factory(ref)

    async def watch(self, run_id: str, timeout: float = 0.0) -> dict[str, Any]:
        return await watch_factory(run_id, timeout)

    def help(self) -> str:
        """Return the embedded factory authoring reference and API guide."""
        return FACTORY_HELP


# Display MIME the host collects into the cell card's transcript row: one per read.
_TRANSCRIPT_READ_MIME = "application/vnd.beehive.transcript-read+json"


def _message_text(message: dict[str, Any]) -> str:
    role = message["role"]
    if role in ("compactionSummary", "branchSummary"):
        return message.get("summary", "")
    if role == "bashExecution":
        return "\n".join(part for part in (message.get("command"), message.get("output")) if part)
    content = message.get("content")
    if isinstance(content, str):
        return content
    return "\n".join(block["text"] for block in content or [] if block.get("type") == "text")


def _message_timestamp(message: dict[str, Any]) -> int | None:
    value = message.get("timestamp")
    if isinstance(value, str):
        # Custom rows carry their row's ISO time; every other row carries epoch ms.
        return round(datetime.fromisoformat(value).timestamp() * 1000)
    return None if value is None else int(value)


def _roles(role: str | tuple[str, ...]) -> list[str]:
    return [role] if isinstance(role, str) else list(role)


class _RLMSessionNamespace:
    """A session's transcript as data: ``await rlm.session.messages()``."""

    async def messages(
        self,
        start: int = -10,
        limit: int = 10,
        *,
        role: str | tuple[str, ...] = "*",
        agent: str | RLMSpawnHandle | RLMSubagent | None = None,
    ) -> list[RLMMessage]:
        """Return ``rows[start:][:limit]`` of a session's transcript on the active branch.

        ``rows`` are the messages whose role matches ``role`` (an fnmatch glob or a
        tuple of globs), oldest first, including the messages compaction summarized
        away (each compaction appears in place as a ``compactionSummary`` message).
        ``start`` counts from the end when negative. Each message's ``index`` is its
        position in ``rows``. ``agent`` reads a nuclear-family member's transcript
        instead of this session's: a name, child id, session id, spawn handle, or
        ``list_subagents()`` row.
        """
        if limit < 0:
            raise ValueError("limit must not be negative")
        roles = _roles(role)
        reply = await _read_transcript(start, limit, roles, agent)
        messages = [
            RLMMessage(
                index=row["index"],
                id=row["id"],
                role=row["message"]["role"],
                text=_message_text(row["message"]),
                timestamp=_message_timestamp(row["message"]),
                raw=row["message"],
            )
            for row in reply["messages"]
        ]
        first = messages[0].index if messages else None
        read = {"returned": len(messages), "first": first, "total": reply["total"], "roles": roles}
        if agent is not None:
            read["agent"] = reply["agent"]
        emit({_TRANSCRIPT_READ_MIME: read})
        return messages

    async def count(
        self,
        role: str | tuple[str, ...] = "*",
        *,
        agent: str | RLMSpawnHandle | RLMSubagent | None = None,
    ) -> int:
        """Return how many messages of the transcript match ``role`` (``agent`` as in ``messages``)."""
        reply = await _read_transcript(0, 0, _roles(role), agent)
        return reply["total"]

    async def context(
        self, session: str | RLMSpawnHandle | RLMSubagent | RLMCreateSessionHandle | None = None
    ) -> list[dict[str, Any]]:
        """The model-visible message list of a session (default: this one), as raw dicts.

        ``session`` is any resident session's active id, a spawn handle, a
        ``list_subagents()`` row, or a ``create_session`` handle. This is what the model receives next turn: compacted
        history appears as its ``compactionSummary`` message.
        """
        reply = await host_request("rlm.session.context", {"op": "get", **(await _context_target(session))})
        return reply["context"]["messages"]

    async def set_context(
        self,
        messages: list[dict[str, Any]],
        session: str | RLMSpawnHandle | RLMSubagent | RLMCreateSessionHandle | None = None,
    ) -> bool:
        """Replace a session's model-visible context; its next turn sees exactly ``messages``.

        New messages need only ``role`` and ``content`` (timestamps and assistant
        bookkeeping are filled in). History stays append-only: the edit is recorded
        as a new compaction plus the messages. Refused while the target is running a
        turn or compacting, so it does not work on this session's own running turn.
        Returns False when ``messages`` equals the current context (nothing written).
        """
        if not isinstance(messages, list):
            raise TypeError(f"messages must be a list, got {type(messages).__name__}")
        reply = await host_request(
            "rlm.session.context", {"op": "set", "messages": messages, **(await _context_target(session))}
        )
        return bool(reply.get("changed"))


    async def compact(
        self,
        session: str | RLMSpawnHandle | RLMSubagent | RLMCreateSessionHandle,
        instructions: str | None = None,
    ) -> dict[str, Any]:
        """Compact another session's context with the normal summarizer (like its ``/compact``).

        ``instructions`` focus the summary. Any turn the target is running is aborted first.
        To compact this session, use ``compact.run()``.
        """
        if session is None:
            raise ValueError("session is required; use compact.run() for this session")
        payload = {"op": "compact", **(await _context_target(session))}
        if instructions is not None:
            payload["instructions"] = instructions
        return await host_request("rlm.session.context", payload)

    async def resume(
        self, session: str | RLMSpawnHandle | RLMSubagent | RLMCreateSessionHandle | None = None
    ) -> dict[str, Any]:
        """Resume a session whose queued input is suspended (after an abort or compaction).

        Fixes "Cannot admit a session action while queued session input is suspended":
        its queued messages run and it accepts agent messages again. Default: this session.
        """
        return await host_request("rlm.session.context", {"op": "resume", **(await _context_target(session))})

    async def prompt(
        self,
        session: str | RLMSpawnHandle | RLMSubagent | RLMCreateSessionHandle,
        message: str,
        *,
        mode: str = "followUp",
    ) -> dict[str, Any]:
        """Send ``message`` to another session as a user message, as if its user typed it.

        It starts a turn when the target is idle. While the target works, ``mode="followUp"``
        (default) queues it until the turn ends and ``mode="steer"`` delivers it mid-turn.
        It also lifts a suspended queue. Unlike ``agent_message.send``, the target sees a plain
        user turn, not an inbox notice.
        """
        if not isinstance(message, str) or not message.strip():
            raise ValueError("message must be a non-empty string")
        if mode not in ("followUp", "steer"):
            raise ValueError('mode must be "followUp" or "steer"')
        target = await _context_target(session)
        if not target:
            raise ValueError("session is required")
        return await host_request("rlm.session.context", {"op": "prompt", "message": message, "mode": mode, **target})

async def _context_target(session: Any) -> dict[str, str]:
    """A session id string, a create_session handle, a subagent row, or a spawn handle."""
    if session is None:
        return {}
    if isinstance(session, str):
        return {"session": session}
    if isinstance(session, RLMSpawnHandle):
        rows = [row for row in await list_subagents() if row.rlm_child_id == session.rlm_child_id]
        session = rows[0] if rows else None
    active = getattr(session, "active_session_id", None)
    if not active:
        raise ValueError("that subagent has no live session to target")
    return {"session": active}


async def _read_transcript(
    start: int, limit: int, roles: list[str], agent: str | RLMSpawnHandle | RLMSubagent | None
) -> dict[str, Any]:
    request = {"start": start, "limit": limit, "roles": roles}
    if agent is None:
        return await host_request("rlm.session.messages", request)
    target = _collect_target_selector(agent, "agent")
    return await host_request("agent_observe.session_messages", {**request, "target": target})


class _RLMNamespace:
    harness = _harness_state
    session = _RLMSessionNamespace()
    get_harness_state = staticmethod(get_harness_state)
    release = staticmethod(release)
    context_note = staticmethod(context_note)

    async def spawn(
        self,
        prompt: str,
        *,
        name: str,
        model: str | None = None,
        thinking: str | None = None,
        cwd: str | None = None,
    ) -> RLMSpawnHandle:
        return await spawn(prompt, name=name, model=model, thinking=thinking, cwd=cwd)

    async def create_session(
        self,
        prompt: str,
        name: str | None = None,
        model: str | None = None,
        thinking: str | None = None,
        cwd: str | None = None,
    ) -> RLMCreateSessionHandle:
        return await create_session(prompt, name=name, model=model, thinking=thinking, cwd=cwd)

    async def find_models(self, query: str = "", limit: int = 8) -> list[RLMModel]:
        return await find_models(query, limit)

    async def list_subagents(self, *, full: bool = False) -> RLMSubagentRoster:
        return await list_subagents(full=full)

    async def progress_note(self, message: str) -> RLMProgressNoteResult:
        return await progress_note(message)

    async def delete_subagent(self, target: str | RLMSubagent | RLMSpawnHandle) -> RLMSubagent:
        return await delete_subagent(target)

    async def rename(
        self,
        new_name: str,
        *,
        session_id: str | RLMSpawnHandle | RLMSubagent | None = None,
    ) -> str:
        return await rename(new_name, session_id=session_id)

    async def collect(self, targets: Any = None, *, timeout_ms: int = 0) -> list[RLMChildResult]:
        return await collect(targets, timeout_ms=timeout_ms)

    async def end_turn(self) -> dict[str, Any]:
        return await end_turn()

    factory = _RLMFactoryNamespace()
    inbox = _RLMInboxNamespace()
    workflows = _WorkflowNamespace()

    def __call__(self, *args: Any, **kwargs: Any) -> Any:
        raise TypeError(_NOT_CALLABLE_MESSAGE)

    # AttributeError keeps hasattr() semantics intact while still naming the replacement.
    def __getattr__(self, name: str) -> Any:
        if name == "run":
            raise AttributeError(_RENAMED_RUN_MESSAGE)
        raise AttributeError(f"'rlm' object has no attribute {name!r}")


rlm = _RLMNamespace()
harness = _harness_state
factory = rlm.factory
workflows = rlm.workflows


class _NotCallableModule(types.ModuleType):
    def __call__(self, *args: Any, **kwargs: Any) -> Any:
        raise TypeError(_NOT_CALLABLE_MESSAGE)


sys.modules[__name__].__class__ = _NotCallableModule

__all__ = [
    "BashHandle",
    "BashResult",
    "HarnessEntry",
    "HarnessScope",
    "HarnessState",
    "McpIntegration",
    "McpToolError",
    "NotEnabled",
    "RLMCreateSessionHandle",
    "RLMInboxCount",
    "RLMInboxMessage",
    "RLMMessage",
    "RLMModel",
    "RLMProgressNoteResult",
    "RLMSpawnHandle",
    "RLMSubagent",
    "RLMSubagentRoster",
    "RLMSubagentActivity",
    "create_session",
    "RefinementEvent",
    "bash",
    "delete_subagent",
    "emit",
    "end_turn",
    "find_models",
    "get_harness_state",
    "harness",
    "host_request",
    "inbox_count",
    "inbox_read",
    "list_subagents",
    "persistent_shells",
    "progress_note",
    "release",
    "context_note",
    "rename",
    "rlm",
    "spawn",
    "workflows",
]

# Lazily re-export the MCP base class. Kept lazy so `import rlm` never requires
# the optional `mcp` SDK — only integration packages that subclass it do.
_LAZY_MCP = {"McpIntegration", "McpToolError", "NotEnabled"}


def __getattr__(name: str) -> Any:  # noqa: D401 - module-level lazy attr hook
    if name in _LAZY_MCP:
        from . import mcp_base

        return getattr(mcp_base, name)
    return getattr(rlm, name)
