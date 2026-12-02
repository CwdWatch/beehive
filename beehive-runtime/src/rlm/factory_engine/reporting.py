"""Read-side views of factory runs (status, graph, watch, wire activity) and the wire frame size cap."""

from __future__ import annotations

import copy
import json
import math
from typing import Any

from .spec import (
    MAX_TRANSITIONS_CAP,
    NODE_LIFECYCLE_DEFAULT,
    NODE_RETRIES_DEFAULT,
    RUN_FAILURE_POLICY_DEFAULT,
    RUN_MAX_CHILDREN_DEFAULT,
    RUN_MAX_PARALLEL_DEFAULT,
    STATE_ENTRY_DEFAULT,
    STATE_MAX_ENTRIES_DEFAULT,
    TRANSITION_ON_KINDS,
    _is_int,
    _is_number,
    canonicalize_factory_spec,
)
from .run_state import (
    ACTIVITY_ACTIONS,
    ACTIVITY_TIMEOUT_MS_CAP,
    ANSWER_CAPTURE_CAP,
    EVENT_WINDOW,
    FACTORY_FRAME_CAP,
    FactoryRun,
    GRAPH_EVENTS_TAIL,
    GRAPH_RUNS_WINDOW,
    LAST_FIRED_WINDOW,
    WATCH_TIMEOUT_CAP_SECONDS,
    _StateEntry,
    _StateRun,
)
from .gate import (
    require_factory_enabled,
)


class _FactoryReporting:
    """Read-side views of factory runs: status, graph and watch snapshots, and the wire activity entry point."""

    async def status(self, run_id: str) -> dict[str, Any]:
        """State states, the trailing event window, elapsed time, and usage.

        Each call marks the events the parent has not seen yet
        (``recorded``/``arrived``) ``delivered``; ``shown`` events keep their
        stage because their notice already reached the parent conversation,
        so the stage taxonomy stays observable. The returned window is the
        last ``EVENT_WINDOW`` events.
        Raises ``ValueError`` for an unknown run id.
        """
        run = self._require_run(run_id)
        nodes = [self._state_report(run.states[state_id]) for state_id in run.order]
        for event in run.events:
            if event["stage"] in ("recorded", "arrived"):
                event["stage"] = "delivered"
        payload: dict[str, Any] = {
            "run_id": run.run_id,
            "spec_id": run.spec_id,
            "name": run.name,
            "state": run.state,
            "nodes": nodes,
            "events": [dict(event) for event in run.events[-EVENT_WINDOW:]],
            "elapsed_ms": int((self._now_fn() - run.started_at) * 1000),
            "usage": self._usage_report(run),
        }
        # The M4 oversight signal: every state whose latest terminal entry
        # carried a provisional answer (a child exit, or a settle whose
        # declared output never bound) needs verification — root-visible
        # without ledger archaeology.
        needs_verify = [
            state_id
            for state_id in run.order
            if any(entry.needs_verify for entry in run.states[state_id].entries)
        ]
        if needs_verify:
            payload["needs_verify"] = needs_verify
        # A paused run carries the LAST failed admission/bind error and a
        # one-line remedy (the M6 class), so the operator reads WHAT failed
        # and what to do next from status() alone.
        if run.state == "paused":
            payload["pause_reason"] = run.pause_reason
            if run.last_error is not None:
                payload["last_error"] = run.last_error
                payload["remedy"] = (
                    f"resume with await rlm.factory.resume('{run.run_id}') to re-admit the "
                    "failed state's entry as a fresh attempt (same rendered prompt, no extra "
                    "max_entries); author the state with failure_policy 'continue' to run its "
                    "dependents past a failure instead"
                )
        return payload

    def _state_report(
        self, state: _StateRun, *, include_answer: bool = True
    ) -> dict[str, Any]:
        """One state's live report, the exact ``status()`` node shape.

        The graph snapshot reuses it verbatim so the fused view is
        ``status()``'s data plus the static graph (``include_answer=False``
        drops the settle answer preview on the compact host lane, where
        nothing renders answers). The report carries the stage's agent
        occupancy — ``running`` (admitted children in flight) and
        ``queued`` (prepared instances waiting for a parallel slot) —
        so every surface reads "how many agents are at this stage"
        without re-deriving it from the instance rows; both keys are
        single words, so the wire's camelCase conversion carries them
        unchanged.
        """
        report: dict[str, Any] = {
            "id": state.state_id,
            "status": state.status,
            "lifecycle": state.lifecycle,
            "attempts": sum(
                instance.attempt for entry in state.entries for instance in entry.instances
            ),
            "entries_used": state.entries_used,
            "max_entries": state.max_entries,
            "entries": [
                self._entry_report(entry) for entry in state.entries
            ],
            "instances": [
                {
                    "index": instance.index,
                    "entry": entry.index,
                    "status": instance.status,
                    "attempt": instance.attempt,
                    "child": instance.child_id,
                    "duration_ms": instance.duration_ms,
                    "error": instance.error,
                }
                for entry in state.entries
                for instance in entry.instances
            ],
            "running": sum(
                1
                for entry in state.entries
                for instance in entry.instances
                if instance.status == "running"
            ),
            "queued": sum(
                1
                for entry in state.entries
                for instance in entry.instances
                if instance.status == "pending"
            ),
        }
        if include_answer:
            latest = state.latest_settle()
            if latest is not None and latest.answer:
                # The report previews the settle answer compactly; the
                # full binding text stays on the entry.
                report["answer_preview"] = latest.answer[:ANSWER_CAPTURE_CAP]
        if state.error is not None:
            report["error"] = state.error
        if any(entry.needs_verify for entry in state.entries):
            report["needs_verify"] = True
        return report

    def _entry_report(self, entry: _StateEntry) -> dict[str, Any]:
        """One entry's report row: its status/error plus, for a needs-verify
        entry, the provisional answer the child exit captured (compacted)."""
        row: dict[str, Any] = {"index": entry.index, "status": entry.status, "error": entry.error}
        if entry.needs_verify:
            row["needs_verify"] = True
            provisional = next(
                (
                    instance.answer
                    for instance in reversed(entry.instances)
                    if instance.provisional and instance.answer
                ),
                None,
            )
            if provisional is not None:
                row["provisional_answer"] = provisional[:ANSWER_CAPTURE_CAP]
        return row

    def _usage_report(self, run: FactoryRun) -> dict[str, Any]:
        """The usage block ``status()`` returns; the graph snapshot reuses it."""
        return {
            "spawns": run.spawn_count,
            "settled": run.settle_count,
            "tool_uses": run.tool_use_total,
            "max_parallel": run.max_parallel,
            "max_children": run.max_children,
            "running": self._running_instance_count(run),
            "transitions_fired": run.transitions_fired,
        }

    def _last_fired(self, run: FactoryRun) -> list[dict[str, Any]]:
        """The trailing fired transitions (newest firing first, at most
        ``LAST_FIRED_WINDOW`` edges) for the diagram's edge marking. The
        ledger is the authority: an edge that fired twice keeps its latest
        firing only."""
        latest: dict[str, dict[str, Any]] = {}
        for event in run.events:
            if event.get("kind") != "transition_fired":
                continue
            from_field = event.get("from")
            # The guard rides the edge's identity: two guarded transitions
            # may share one from+to pair, and the diagram's fired marking
            # needs the one that actually fired (the event's ``when``).
            edge = {
                "from": from_field,
                "to": event.get("to"),
                "seq": event.get("seq"),
                "when": event.get("when"),
            }
            latest[
                f"{json.dumps(from_field, sort_keys=True)}->{event.get('to')}"
                f"@{json.dumps(event.get('when'), sort_keys=True, default=str)}"
            ] = edge
        ordered = sorted(latest.values(), key=lambda edge: edge["seq"], reverse=True)
        return ordered[:LAST_FIRED_WINDOW]

    def _graph_events(self, run: FactoryRun, *, compact: bool) -> list[dict[str, Any]]:
        """The trailing event window. The compact host lane sheds answer
        payloads (the ``answer_captured`` rows) and carries the shorter
        ``GRAPH_EVENTS_TAIL`` tail; the agent lane sees ``status()``'s full
        ``EVENT_WINDOW`` window with stages untouched (``graph`` is a pure
        read; only ``status()`` marks events delivered)."""
        window = run.events[-(GRAPH_EVENTS_TAIL if compact else EVENT_WINDOW) :]
        events = [dict(event) for event in window]
        if compact:
            events = [event for event in events if event.get("kind") != "answer_captured"]
        return events

    def _graph_snapshot(self, run: FactoryRun, *, compact: bool) -> dict[str, Any]:
        """One live run's fused snapshot: the machine structure plus the
        live overlay (nodes, active nodes, last-fired edges, events tail,
        usage, budget consumed)."""
        elapsed_ms = int((self._now_fn() - run.started_at) * 1000)
        return {
            "run_id": run.run_id,
            "spec_id": run.spec_id,
            "name": run.name,
            "state": run.state,
            "pause_reason": run.pause_reason,
            "elapsed_ms": elapsed_ms,
            "machine": _machine_structure(
                run.machine,
                {
                    state_id: (run.states[state_id].model, run.states[state_id].thinking)
                    for state_id in run.order
                },
            ),
            "nodes": [
                self._state_report(run.states[state_id], include_answer=not compact)
                for state_id in run.order
            ],
            # Activity is children-shaped, not entry-shaped alone: a
            # foreach entry that failed permanently (failure_policy
            # continue) is terminal at the entry layer while its
            # admitted siblings still run -- the quiescence contract
            # (_run_complete) counts those instances, and the node report
            # carries them as the stage's occupancy, so a stage with
            # live children stays in the overlay exactly while its
            # occupancy label can be nonzero.
            "active_nodes": [
                state_id
                for state_id in run.order
                if any(
                    entry.status in ("pending", "running")
                    or any(
                        instance.status in ("pending", "running")
                        for instance in entry.instances
                    )
                    for entry in run.states[state_id].entries
                )
            ],
            "last_fired": self._last_fired(run),
            "events": self._graph_events(run, compact=compact),
            "usage": self._usage_report(run),
            "budget": {"limit_ms": run.run_budget_ms, "consumed_ms": elapsed_ms},
        }

    def _spec_snapshot(
        self, spec_id: str, canonical: dict[str, Any], *, compact: bool
    ) -> dict[str, Any]:
        """A stored spec's static graph: no live run exists, so the overlay
        reports the shape a fresh run starts from (nothing entered, nothing
        consumed). The compact flag is accepted for lane symmetry; a spec
        graph carries no answers to shed."""
        run_block = canonical["run"]
        return {
            "run_id": None,
            "spec_id": spec_id,
            "name": None,
            "state": None,
            "pause_reason": None,
            "elapsed_ms": 0,
            "machine": _machine_structure(canonical),
            "nodes": [],
            "active_nodes": [],
            "last_fired": [],
            "events": [],
            "usage": None,
            "budget": {"limit_ms": run_block.get("budget_ms"), "consumed_ms": 0},
        }

    def graph(self, ref: str | None = None, *, compact: bool = False) -> dict[str, Any]:
        """One machine's structure fused with live runtime state.

        ``ref`` naming a live run id returns that run's fused snapshot
        (``status()``'s data plus the static graph and the diagram overlay);
        ``ref`` naming a stored factory spec id returns the static
        structure with no live overlay. ``ref=None`` returns every live
        run's snapshot, oldest run first, as ``{"runs": [...]}`` (the view
        lane's polling shape). Raises ``ValueError`` when ``ref`` names
        neither a live run nor a stored spec, or a stored spec fails its
        own validation.
        """
        if ref is None:
            # Insertion order is start order (runs append to the registry),
            # so the oldest run reports first; a clock tie between two
            # starts never shuffles the panels. The unscoped list is
            # BOUNDED: every live run reports (the dock's count and the
            # view's panels stay exact), and the terminal history keeps
            # at most the newest ``GRAPH_RUNS_WINDOW`` runs — the wire cap
            # would drop older terminal runs anyway, and the bound keeps
            # one polling reply's construction O(window), not
            # O(registry) (the registry retains every run it ever
            # hosted; by-ref snapshots stay available for all of them).
            # Liveness is children-shaped, not state-shaped alone: a
            # ``done``/``failed`` run whose instances are still in
            # flight (the resident lifecycle — admitted residents never
            # block completion, and the finished milestone tells the
            # operator to ``rlm.factory.stop()`` them) is LIVE, so the
            # page keeps the run and its stop control while any child
            # runs; the terminal history window holds only runs with no
            # child in flight.
            live_states = ("running", "stopping", "paused")
            # The registry's insertion order is start order, so the list's
            # tail is the newest terminal history.
            terminal_ids = [
                run.run_id
                for run in self._runs.values()
                if run.state not in live_states and self._running_instance_count(run) == 0
            ]
            newest_terminal_ids = set(terminal_ids[-GRAPH_RUNS_WINDOW:])
            return {
                "runs": [
                    self._graph_snapshot(run, compact=compact)
                    for run in self._runs.values()
                    if run.state in live_states
                    or self._running_instance_count(run) > 0
                    or run.run_id in newest_terminal_ids
                ]
            }
        run = self._runs.get(ref)
        if run is not None:
            return self._graph_snapshot(run, compact=compact)
        harness = self._resolve_harness()
        entry = harness.get("factory", ref)
        if entry is None:
            raise ValueError(f"unknown factory run or spec {ref!r}")
        arguments = entry.arguments if isinstance(entry.arguments, dict) else {}
        spec = arguments.get("machine")
        if spec is None:
            spec = arguments.get("dag")
        try:
            canonical = canonicalize_factory_spec(spec)
        except ValueError as exc:
            raise ValueError(f"factory spec {ref!r} does not validate: {exc}") from exc
        return self._spec_snapshot(entry.id, canonical, compact=compact)

    def _signature(self, run: FactoryRun) -> tuple[Any, ...]:
        """The run's live shape a watch treats as a change: the run state,
        every state's entries and per-instance statuses, and the transition
        counter. Ledger-only movement (backoff notices, repeated
        milestones) leaves the shape unchanged, so the wait re-arms instead
        of waking the caller with an identical graph (no per-transition
        spam at the watch surface either).
        """

        def state_shape(state: _StateRun) -> tuple[Any, ...]:
            return (
                state.status,
                state.entries_used,
                tuple(
                    (entry.index, entry.status, tuple(i.status for i in entry.instances))
                    for entry in state.entries
                ),
            )

        return (
            run.state,
            run.pause_reason,
            run.transitions_fired,
            tuple((state_id, state_shape(run.states[state_id])) for state_id in run.order),
        )

    async def watch(
        self, run_id: str, timeout: float = 0.0, *, compact: bool = False
    ) -> dict[str, Any]:
        """Block until the run's state/instance shape changes or the bounded
        ``timeout`` (seconds, capped at ``WATCH_TIMEOUT_CAP_SECONDS``)
        elapses, then return the same fused snapshot ``graph()`` returns
        with one extra ``changed`` key: whether a change ended the wait or
        the deadline did. An already-changed run returns immediately; the
        clock and sleep are the executor's injected pair, so the wait is
        testable and bounded on the same lane the control loop uses.
        Raises ``ValueError`` for an unknown run id or a negative or
        non-numeric timeout.
        """
        import asyncio

        run = self._require_run(run_id)
        # NaN passes every arithmetic check (every comparison is false), so
        # it must be rejected by identity: a NaN deadline would reach
        # asyncio.sleep, which raises instead of returning the bounded
        # snapshot (a NaN timeout is not a number here).
        if not _is_number(timeout) or math.isnan(float(timeout)):
            raise ValueError("timeout must be a non-negative number of seconds")
        if timeout < 0:
            raise ValueError("timeout must be a non-negative number of seconds")
        timeout = min(float(timeout), WATCH_TIMEOUT_CAP_SECONDS)
        deadline = self._now_fn() + timeout
        baseline = self._signature(run)
        changed = False
        while True:
            if self._signature(run) != baseline:
                changed = True
                break
            remaining = deadline - self._now_fn()
            if remaining <= 0:
                break
            waiter = asyncio.get_running_loop().create_future()
            run.watchers.append(waiter)
            sleeper = asyncio.ensure_future(self._sleep_fn(remaining))
            try:
                await asyncio.wait({sleeper, waiter}, return_when=asyncio.FIRST_COMPLETED)
            finally:
                if waiter in run.watchers:
                    run.watchers.remove(waiter)
                sleeper.cancel()
                try:
                    await sleeper
                except asyncio.CancelledError:
                    pass
        snapshot = self._graph_snapshot(run, compact=compact)
        return {"changed": changed, **snapshot}

    async def activity(self, request: dict[str, Any]) -> Any:
        """Handle one out-of-band ``factory_activity`` request frame (the
        host bridge's lane): route the action to ``graph``/``status``/
        ``watch``/``run``/``stop``/``resume`` and return the reply's result
        payload. Raises ``ValueError`` for malformed requests and unknown
        runs/specs (the reply carries it as the error reason). ``graph``
        and ``watch`` answer with the compact snapshots (the host lane
        renders diagrams, not answers); ``run`` is the lane that starts a
        run from the daemon or TUI, so it rides the full ``run()``
        validation. The reply's result payload carries the WIRE's
        camelCase keys (``_wire_payload`` re-keys the snake_case rows: the
        protocol's request frame is camelCase end to end) — the
        conversation API (``rlm.factory.graph()`` in-kernel) stays
        snake_case.
        """
        # The lane rides the same opt-in gate as the namespace: while
        # ``factory.enabled`` is off, every activity action -- ``run``
        # included, which would otherwise bypass the namespace's gate --
        # refuses with the one refusal message.
        require_factory_enabled()
        action = request.get("action")
        if action not in ACTIVITY_ACTIONS:
            raise ValueError(f"unknown factory activity action {action!r}")
        run_id = request.get("runId")
        spec_id = request.get("specId")
        for key, value in (("runId", run_id), ("specId", spec_id)):
            if value is not None and not isinstance(value, str):
                raise ValueError(f"factory activity {key} must be a string when provided")
        timeout_ms = request.get("timeoutMs")
        if timeout_ms is None:
            timeout_ms = 0
        if not _is_int(timeout_ms) or not 0 <= timeout_ms <= ACTIVITY_TIMEOUT_MS_CAP:
            raise ValueError(
                f"factory activity timeoutMs must be an integer between 0 and {ACTIVITY_TIMEOUT_MS_CAP}"
            )
        if action == "graph":
            return _wire_payload(self.graph(run_id or spec_id, compact=True))
        if action == "status":
            if not run_id:
                raise ValueError("factory activity status requires runId")
            return _wire_payload(await self.status(run_id))
        if action == "watch":
            if not run_id:
                raise ValueError("factory activity watch requires runId")
            return _wire_payload(
                await self.watch(run_id, timeout_ms / 1000.0, compact=True)
            )
        if action == "run":
            if not spec_id:
                raise ValueError("factory activity run requires specId")
            return _wire_payload(await self.run(spec_id))
        if not run_id:
            raise ValueError(f"factory activity {action} requires runId")
        if action == "stop":
            return _wire_payload(await self.stop(run_id))
        return _wire_payload(await self.resume(run_id))

    # -- setup --------------------------------------------------------------


def _machine_structure(
    machine: dict[str, Any],
    resolved: "dict[str, tuple[str | None, str | None]] | None" = None,
) -> dict[str, Any]:
    """One canonical machine's static graph structure: the run block, every
    state's declared shape (id, entry, lifecycle, caps, spawn settings), the
    transitions with their guards, and the declared state order. Live runs
    pass their resolved spawn settings (``resolved``); spec graphs pass none
    and surface the inline-declared ones only. The diagram layers read the
    declared order, and edge identity pairs ``from`` (a state id, or a join's
    id list) with ``to``.
    """
    run_block = machine.get("run") if isinstance(machine.get("run"), dict) else {}
    run_out: dict[str, Any] = {
        "max_parallel": run_block.get("max_parallel", RUN_MAX_PARALLEL_DEFAULT),
        "max_transitions": run_block.get("max_transitions", MAX_TRANSITIONS_CAP),
        "failure_policy": run_block.get("failure_policy", RUN_FAILURE_POLICY_DEFAULT),
        "max_children": run_block.get("max_children", RUN_MAX_CHILDREN_DEFAULT),
    }
    if "budget_ms" in run_block:
        run_out["budget_ms"] = run_block["budget_ms"]
    states_out: list[dict[str, Any]] = []
    for state in machine["states"]:
        row: dict[str, Any] = {
            "id": state["id"],
            "entry": bool(state.get("entry", STATE_ENTRY_DEFAULT)),
            "lifecycle": state.get("lifecycle", NODE_LIFECYCLE_DEFAULT),
            "max_entries": state.get("max_entries", STATE_MAX_ENTRIES_DEFAULT),
            "retries": state.get("retries", NODE_RETRIES_DEFAULT),
        }
        model, thinking = (resolved or {}).get(state["id"], (None, None))
        subagent = state.get("subagent")
        if "python" in state:
            row["python"] = f"{state['python']['import']}.{state['python']['callable']}"
        elif isinstance(subagent, dict):
            # A resolved live run carries the executor's spawn settings for
            # both subagent forms; a spec graph surfaces the inline-declared
            # ones only (a reference form's settings resolve at run time).
            if model is None and subagent.get("model") is not None:
                model = subagent["model"]
            if thinking is None and subagent.get("thinking") is not None:
                thinking = subagent["thinking"]
            if subagent.get("name"):
                row["subagent"] = subagent["name"]
        else:
            row["subagent"] = subagent
        if model is not None:
            row["model"] = model
        if thinking is not None:
            row["thinking"] = thinking
        states_out.append(row)
    transitions_out: list[dict[str, Any]] = []
    for transition in machine.get("transitions") or []:
        # The snapshot owns its mutable rows: a join's ``from`` list is
        # deep-copied like ``when`` so a consumer mutating the snapshot
        # (appending an unknown source) can never corrupt the active run's
        # machine — a corrupted join would wait for a state that never
        # settles and the transition would never fire.
        row_transition: dict[str, Any] = {
            "from": copy.deepcopy(transition["from"]),
            "to": transition["to"],
            "on": transition.get("on", TRANSITION_ON_KINDS[0]),
        }
        if "when" in transition:
            row_transition["when"] = copy.deepcopy(transition["when"])
        transitions_out.append(row_transition)
    return {
        "run": run_out,
        "states": states_out,
        "transitions": transitions_out,
        "order": [state["id"] for state in machine["states"]],
    }


def _wire_keys(key: str) -> str:
    """snake_case -> the wire's camelCase (``run_id`` -> ``runId``)."""
    head, *rest = key.split("_")
    return head + "".join(part.capitalize() for part in rest)


def _wire_payload(value: Any) -> Any:
    """The activity lane's wire conversion: the ``factory_activity``
    protocol is camelCase end to end (the request frame's ``runId``/
    ``specId``/``timeoutMs``), so the reply's result payload re-keys its
    own snake_case rows to the same wire spelling. Only dict KEYS convert
    (values ride verbatim: state ids, milestone text). A guard dict
    (``output`` + ``op`` — the validated guard signature) rides the wire
    VERBATIM: its structure keys are single words already, and its
    comparison ``value`` mirrors the executor's declared condition
    exactly, so re-keying it would display a condition that no longer
    matches the machine. The in-kernel conversation API
    (``rlm.factory.graph()`` and friends) stays snake_case.
    """
    if isinstance(value, dict):
        if "output" in value and "op" in value:
            return copy.deepcopy(value)
        return {_wire_keys(key): _wire_payload(item) for key, item in value.items()}
    if isinstance(value, list):
        return [_wire_payload(item) for item in value]
    return value


_WIRE_LIVE_RUN_STATES = ("running", "stopping", "paused")


def _wire_run_row_is_live(row: Any) -> bool:
    """Whether a wire run row is LIVE in the dock/page sense — the same
    rule the TUI's ``is_live`` reads and the unscoped list builds (a live
    state, or children still in flight): the wire cap's eviction must
    never silently drop a row the dock counts and the factory disable
    guard trusts (every live run reports — the live-exactness contract)."""
    if not isinstance(row, dict):
        return False
    if row.get("state") in _WIRE_LIVE_RUN_STATES:
        return True
    usage = row.get("usage")
    return isinstance(usage, dict) and usage.get("running", 0) > 0


def _shed_runs_frame(runs: list[Any]) -> bool:
    """One shed step for an all-runs reply under the wire cap, newest data
    kept longest: a run row's event tail trims from its oldest end first
    (the by-ref reply's own trim rule, applied per row, oldest row first),
    then the oldest DROPPABLE row drops — a live row never silently drops
    (the count and panels read it; the honest answer for a frame only
    live rows cannot fit is the loud failure). At least one row always
    stays, so a reply never claims a registry it did not read. Returns
    whether one step shed; ``False`` means only unsheddable rows remain."""
    for row in runs:
        if not isinstance(row, dict):
            continue
        tail = row.get("events")
        if isinstance(tail, list) and len(tail) > 1:
            tail.pop(0)
            return True
    if len(runs) > 1:
        for index, row in enumerate(runs):
            if not _wire_run_row_is_live(row):
                runs.pop(index)
                return True
    return False


def _cap_factory_frame(frame: dict[str, Any]) -> None:
    """Keep one reply under the ``FACTORY_FRAME_CAP`` wire cap. Compacted
    snapshots already shed answer payloads, so the events tail trims from
    the oldest end first; an all-runs reply sheds the same way — each
    row's event tail floors before any whole row drops, and the drop
    takes the oldest DROPPABLE row (a live row never silently drops: the
    dock's count, the page's panels, and the factory disable guard read
    this list, and every live run reports). A frame that still cannot fit
    fails loudly (a graph must never truncate silently)."""
    while len(json.dumps(frame)) > FACTORY_FRAME_CAP:
        result = frame.get("result")
        events = result.get("events") if isinstance(result, dict) else None
        if isinstance(events, list) and len(events) > 1:
            events.pop(0)
            continue
        runs = result.get("runs") if isinstance(result, dict) else None
        if isinstance(runs, list) and _shed_runs_frame(runs):
            continue
        frame.pop("result", None)
        frame["status"] = "error"
        frame["reason"] = "factory activity reply exceeds the wire cap"
        return
    # A non-finite float anywhere in the frame would serialize as the
    # non-JSON tokens NaN/Infinity and break every strict consumer of
    # the reply (the host bridge's parser included) — validation blocks
    # them at the machine's source; this belt fails loudly if one ever
    # slips through, instead of emitting the token.
    try:
        json.dumps(frame, allow_nan=False)
    except ValueError:
        frame.pop("result", None)
        frame["status"] = "error"
        frame["reason"] = "factory activity reply contains non-finite values"
