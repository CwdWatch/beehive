"""The factory executor: runs canonicalized state machines through the RLM supervisor."""

from __future__ import annotations

import copy
import json
import math
import time
from pathlib import Path
from typing import Any, Callable
from uuid import uuid4

from .spec import (
    NODE_RETRIES_DEFAULT,
    RUN_FAILURE_POLICY_DEFAULT,
    STATE_MAX_ENTRIES_DEFAULT,
    canonicalize_factory_spec,
)
from .run_state import (
    ANSWER_BINDING_CAP,
    ANSWER_CAPTURE_CAP,
    BACKOFF_BASE_SECONDS,
    BACKOFF_CAP_SECONDS,
    BACKOFF_MAX_ATTEMPTS,
    FactoryRun,
    INFRA_VERIFY_QUIET_SECONDS,
    POLL_TIMEOUT_MS,
    PYTHON_STATE_TIMEOUT_MS_DEFAULT,
    TERMINAL_ENTRY_STATUSES,
    _NodeInstance,
    _PythonProcess,
    _StateEntry,
    _StateRun,
    _guard_passes,
    _is_infra_error,
    _is_rate_limit_error,
    _parse_json_output,
    _python_outputs,
    _render_prompt,
    _spawn_label,
    _validate_spawn_settings,
)
from .reporting import (
    _FactoryReporting,
)
from .machine_library import (
    MachineFile,
)


class FactoryExecutor(_FactoryReporting):
    """Runs canonicalized state-machine factories through the existing RLM supervisor.

    Ownership split: the supervisor owns the children (admission via
    ``rlm.spawn``, settlement via ``rlm.collect``, cancellation via
    ``rlm.delete_subagent``); this executor owns the run state in kernel
    memory. Every host call resolves through the module-level ``rlm``
    functions and ``host_request`` at call time, so tests can patch
    ``rlm.host_request``. ``now`` (default ``time.monotonic``) and ``sleep``
    (default ``asyncio.sleep``) are injectable: budgets measure admission
    to settlement and rate-limit backoff is testable with fake sleeps.

    Machine semantics: admission enters every entry state; each settle is
    queued and its outgoing transitions evaluated once -- every guard that
    passes fires (fan-out is legal), a fire enters the target unless it is
    out of ``max_entries`` (recorded as ``transition_blocked``), and a
    self-loop or back-edge re-enters its target with freshly re-bound
    inputs. A run completes at quiescence: no state entry in flight
    (pending/running/waiting) and no unevaluated settle.

    Runs do not survive a kernel restart (the registry lives in kernel
    memory); children are supervisor-owned and keep running, so
    ``rlm.list_subagents`` can still see and stop them after a restart.
    """


    def __init__(
        self,
        *,
        now: "Callable[[], float] | None" = None,
        sleep: "Callable[[float], Any] | None" = None,
        harness: Any = None,
    ) -> None:
        import asyncio

        self._now_fn: Callable[[], float] = now or time.monotonic
        self._sleep_fn: Callable[[float], Any] = sleep or asyncio.sleep
        self._harness = harness
        self._runs: dict[str, FactoryRun] = {}

    # -- public API ---------------------------------------------------------

    async def run(self, spec_id: str, *, name: str | None = None) -> dict[str, Any]:
        """Validate a stored factory spec and start a run of it.

        The dry run happens in two halves. Write time (``create_factory``)
        validated the machine; here ``run`` re-validates and canonicalizes
        it (dag sugar compiles to machine form), then resolves every state's
        subagent reference, reporting ALL failures in one ``ValueError`` and
        starting nothing on any failure. The resolved state count and
        ``max_parallel`` are reported in the result; actual admission limits
        (concurrency, tree depth, provider rate limits) are enforced at
        spawn time through the backoff path. Admission enters every entry
        state up to ``max_parallel``, records handles, and returns; a
        background asyncio task continues the run, so the calling model turn
        ends immediately (nonblocking).
        """
        harness = self._resolve_harness()
        entry = harness.get("factory", spec_id)
        if entry is None:
            raise ValueError(f"unknown factory spec {spec_id!r}")
        arguments = entry.arguments if isinstance(entry.arguments, dict) else {}
        spec = arguments.get("machine")
        if spec is None:
            spec = arguments.get("dag")
        canonical = canonicalize_factory_spec(spec)
        resolved, reference_errors = self._resolve_subagents(harness, canonical)
        if reference_errors:
            raise ValueError("; ".join(reference_errors))
        run = self._create_run(entry.id, canonical, resolved, name=name)
        return await self._launch_run(run)

    async def run_machine(
        self, machine: MachineFile, *, machine_path: Path | None = None, name: str | None = None
    ) -> dict[str, Any]:
        """Validate a library machine and start a run of it.

        Harness entries remain runtime instances; machines in the library
        are templates, so a library run never creates one. The machine's
        spec goes through the same validation and canonicalization as a
        stored entry's (``canonicalize_factory_spec``), the run records the
        machine's name as its spec id, and the result reports the machine
        fields so a caller can trace the run back to the library file.
        """
        canonical = canonicalize_factory_spec(machine.spec)
        harness = self._resolve_harness()
        resolved, reference_errors = self._resolve_subagents(harness, canonical)
        if reference_errors:
            raise ValueError("; ".join(reference_errors))
        run = self._create_run(machine.name, canonical, resolved, name=name)
        result = await self._launch_run(run)
        result["machine"] = machine.name
        if machine_path is not None:
            result["machine_path"] = str(machine_path)
        return result

    async def _launch_run(self, run: FactoryRun) -> dict[str, Any]:
        """Register a run, enter its entry states, and start the control loop.

        Shared by ``run`` (stored entries) and ``run_machine`` (library
        machines): both validate first, so this never sees an invalid
        spec. Nonblocking: admission enters every entry state up to
        ``max_parallel`` and returns; a background task continues the run.
        """
        self._runs[run.run_id] = run
        self._event(
            run, "run_started", detail=f"{len(run.states)} states, max_parallel {run.max_parallel}"
        )
        for state_id in run.order:
            state = run.states[state_id]
            if state.spec.get("entry"):
                self._enter_state(run, state, from_state=None)
        started = await self._spawn_ready(run, generation=run.loop_generation, allow_backoff=False)
        if self._run_complete(run):
            await self._finalize(run)
        elif run.state == "running":
            # A budget pause during the initial admission leaves the run
            # paused with no loop: resuming is the operator's decision.
            self._start_loop(run)
        return {
            "run_id": run.run_id,
            "spec_id": run.spec_id,
            "name": run.name,
            "nodes": len(run.states),
            "max_parallel": run.max_parallel,
            "started": started,
            "pending": self._pending_state_ids(run),
        }

    async def stop(self, run_id: str) -> dict[str, Any]:
        """Cancel every running child of the run and mark it stopped.

        Sets the transitional ``stopping`` state before the first await so
        the control loop cannot admit new children or finalize the run while
        the cancellations are in flight. Idempotent: a second stop returns
        the same result without another ledger event.
        """
        run = self._require_run(run_id)
        # The transitional "stopping" state is guarded as well: two
        # concurrent stop() calls would otherwise both pass a bare
        # "stopped" check, both enter the cancellation pass, and issue
        # duplicate delete_subagent requests plus a second run_stopped
        # ledger event.
        if run.state in ("stopping", "stopped"):
            return {"run_id": run.run_id, "state": run.state, "cancelled": []}
        run.state = "stopping"
        self._touch(run)
        stopped = await self._halt_nonterminal(run, "run stopped")
        run.state = "stopped"
        self._event(run, "run_stopped", detail=f"stopped; {len(stopped)} state(s) cancelled")
        return {"run_id": run.run_id, "state": "stopped", "cancelled": stopped}

    async def resume(self, run_id: str) -> dict[str, Any]:
        """Resume a paused run (escalate, budget, or max_transitions pause).

        An escalate pause holds its failed entry unsettled, so resume
        re-admits that entry first: a fresh attempt of the same rendered
        prompt in the same entry slot -- no extra ``max_entries`` spend,
        fresh ``retries``. The failure only ever propagates to dependents
        under ``failure_policy: "continue"``. A budget or max_transitions
        pause is reported once per run: resuming after it is an explicit
        operator decision and no further budget pauses fire. Raises
        ``ValueError`` when the run is not paused.
        """
        run = self._require_run(run_id)
        if run.state != "paused":
            raise ValueError(f"factory run {run_id!r} is {run.state!r}, not paused")
        # Bump the loop generation FIRST: the pause-path control-loop task
        # may still be winding down (an in-flight milestone await). Its
        # state re-checks would otherwise see "running" again and continue
        # as a SECOND loop, admitting and settling the same instances
        # alongside the loop started below.
        run.loop_generation += 1
        run.state = "running"
        run.pause_reason = None
        # Re-arm the pause notice: the escalate -> resume -> fail-again
        # retry flow must tell the parent about every pause, not only the
        # first. The budget and max_* notices stay one per run.
        run.milestones.discard("paused")
        self._touch(run)
        self._event(run, "resumed", detail="resumed by caller")
        # An escalate pause holds its failed entry unsettled: re-admit it
        # BEFORE anything evaluates or admits, so the retry -- not the
        # failure's propagation -- is what resume runs.
        self._readmit_held_entries(run)
        # Evaluate settles next: a max_transitions pause left transitions
        # mid-settle, and resume continues after the ones that fired.
        await self._evaluate_settles(run)
        # allow_backoff=False: like run(), resume() must never sleep inside
        # the calling model turn; rate-limited admissions defer to the loop.
        started = await self._spawn_ready(run, generation=run.loop_generation, allow_backoff=False)
        if self._run_complete(run):
            await self._finalize(run)
        elif run.state == "running":
            self._start_loop(run)
        return {
            "run_id": run.run_id,
            "state": run.state,
            "started": started,
            "pending": self._pending_state_ids(run),
        }

    def _readmit_held_entries(self, run: FactoryRun) -> None:
        """Re-admit every entry an escalate pause holds unsettled.

        An escalate failure never queues its settle (the pause lands before
        the failure propagates), so a held entry is exactly ``error`` with
        ``is_settle`` unset -- that predicate is the one held-entry
        definition. Resume turns each held entry back into a fresh attempt
        of the SAME entry slot: the errored and cancelled instances re-run
        their rendered prompt (``attempt`` keeps counting, so spawn labels
        stay unique), ``max_entries`` is not spent again, and the
        ``retries`` budget restarts (``retry_base`` moves to the current
        attempt count). A binding-failure entry has no instances: it
        re-binds through the readiness pass, and a still-broken upstream
        settles it into the same pause again.
        """
        for state_id in run.order:
            state = run.states[state_id]
            for entry in state.entries:
                if entry.status != "error" or entry.is_settle:
                    continue
                entry.status = "running" if entry.instances else "pending"
                entry.error = None
                entry.needs_verify = False
                state.error = None
                for instance in entry.instances:
                    if instance.status not in ("error", "cancelled"):
                        continue  # running and done siblings keep their state
                    instance.status = "pending"
                    instance.error = None
                    instance.answer = None
                    instance.provisional = False
                    instance.capture_failed = False
                    instance.rate_limit_streak = 0
                    instance.retry_base = instance.attempt
                    instance.infra_respawned = False
                self._event(
                    run,
                    "readmitted",
                    node=state_id,
                    entry=entry.index,
                    detail="resume re-admits the failed entry (same rendered prompt)",
                )

    # -- graph, watch, host activity ------------------------------------------

    def _resolve_harness(self) -> Any:
        if self._harness is not None:
            return self._harness
        from .. import rlm as rlm_namespace

        return rlm_namespace.harness

    def _require_run(self, run_id: str) -> FactoryRun:
        run = self._runs.get(run_id)
        if run is None:
            raise ValueError(f"unknown factory run {run_id!r}")
        return run

    def _resolve_subagents(
        self, harness: Any, canonical: dict[str, Any]
    ) -> tuple[dict[str, tuple[str, str | None, str | None, str | None]], list[str]]:
        """Resolve every state's subagent reference; collect ALL failures.

        A string reference is a harness subagent entry id or title: its
        content is the prompt template and ``metadata.model``/``metadata.thinking``
        carry optional spawn settings. An inline object uses its own fields;
        its ``name`` (stripped the way the host strips spawn names) labels
        the spawned children.
        """
        resolved: dict[str, tuple[str, str | None, str | None, str | None]] = {}
        errors: list[str] = []
        for state_spec in canonical["states"]:
            state_id = state_spec["id"]
            if "python" in state_spec:
                continue  # python states spawn no child
            reference = state_spec["subagent"]
            if isinstance(reference, dict):
                prompt = reference.get("prompt")
                raw_name = reference.get("name")
                name = raw_name.strip() if isinstance(raw_name, str) else None
                model = reference.get("model")
                thinking = reference.get("thinking")
            else:
                entry = harness.get("subagent", reference)
                if entry is None:
                    entry = next((row for row in harness.list("subagent") if row.title == reference), None)
                if entry is None:
                    errors.append(f"state {state_id!r} references unknown subagent {reference!r}")
                    continue
                prompt = entry.content
                name = None
                metadata = entry.metadata if isinstance(entry.metadata, dict) else {}
                model = metadata.get("model")
                thinking = metadata.get("thinking")
            if not isinstance(prompt, str) or not prompt.strip():
                errors.append(f"state {state_id!r} has an empty subagent prompt")
                continue
            settings_error = _validate_spawn_settings(model, thinking)
            if settings_error is not None:
                errors.append(f"state {state_id!r} {settings_error}")
                continue
            resolved[state_id] = (prompt, name or None, model, thinking)
        return resolved, errors

    def _create_run(
        self,
        spec_id: str,
        canonical: dict[str, Any],
        resolved: dict[str, tuple[str, str | None, str | None, str | None]],
        *,
        name: str | None,
    ) -> FactoryRun:
        run_spec = canonical["run"]
        run = FactoryRun(
            run_id=uuid4().hex,
            spec_id=spec_id,
            name=name,
            machine=canonical,
            started_at=self._now_fn(),
            max_parallel=run_spec["max_parallel"],
            max_transitions=run_spec["max_transitions"],
            max_children=run_spec["max_children"],
            run_budget_ms=run_spec.get("budget_ms"),
        )
        position_of: dict[str, int] = {}
        for position, state_spec in enumerate(canonical["states"]):
            position_of[state_spec["id"]] = position
            state_id = state_spec["id"]
            prompt, name, model, thinking = resolved.get(state_id, (None, None, None, None))
            run.states[state_id] = _StateRun(
                state_id=state_id,
                spec=state_spec,
                position=position,
                prompt_template=prompt,
                name=name,
                model=model,
                thinking=thinking,
                max_entries=state_spec.get("max_entries", STATE_MAX_ENTRIES_DEFAULT),
            )
            run.order.append(state_id)
        for transition in canonical.get("transitions") or []:
            raw_from = transition["from"]
            # A join (from is a list) is visible from EVERY source state's
            # settle evaluation; a single-source transition registers once.
            sources = raw_from if isinstance(raw_from, list) else [raw_from]
            for source in sources:
                run.transitions_from.setdefault(source, []).append(transition)
        return run

    # -- event ledger -------------------------------------------------------

    def _event(
        self,
        run: FactoryRun,
        kind: str,
        *,
        node: str | None = None,
        entry: int | None = None,
        instance: int | None = None,
        detail: str | None = None,
        stage: str = "recorded",
        **extra: Any,
    ) -> dict[str, Any]:
        """Append one ledger entry.

        Stages follow the spec: ``arrived`` (a child answer settled and was
        captured), ``recorded`` (everything else), ``shown`` (a milestone
        notice was injected into the parent conversation), and ``delivered``
        (the parent read the ledger via ``status()``).
        """
        event: dict[str, Any] = {"seq": len(run.events) + 1, "kind": kind, "stage": stage}
        if node is not None:
            event["node"] = node
        if entry is not None:
            event["entry"] = entry
        if instance is not None:
            event["instance"] = instance
        if detail is not None:
            event["detail"] = detail
        event.update(extra)
        run.events.append(event)
        # Every ledger event is an observable mutation, so the watch
        # bookkeeping rides the same seam: bump the revision and resolve
        # every registered watcher. ``watch`` re-checks its signature, so
        # an event that leaves the state/instance shape unchanged (a
        # backoff notice, a repeated milestone) just re-arms the wait.
        self._touch(run)
        return event

    def _touch(self, run: FactoryRun) -> None:
        """Bump the run's watch revision and wake every registered watcher."""
        run.revision += 1
        for waiter in run.watchers:
            if not waiter.done():
                waiter.set_result(run.revision)
        run.watchers = []

    async def _milestone(self, run: FactoryRun, kind: str, detail: str, *, node: str | None = None) -> None:
        """Record a run milestone and inject one quiet notice (one per kind).

        Every milestone lands in the ledger, repeats included. Only the
        parent-visible notice is deduped per kind; ``resume()`` re-arms the
        ``paused`` notice, so each pause after a resume notifies again.
        """
        event = self._event(run, "milestone", milestone=kind, detail=detail, node=node)
        if kind in run.milestones:
            return  # the kind was announced once; the ledger keeps this repeat
        run.milestones.add(kind)
        try:
            from .. import host_request

            payload: dict[str, Any] = {"run_id": run.run_id, "kind": kind, "detail": detail}
            if node is not None:
                payload["node"] = node
            await host_request("factory.progress", payload)
            event["stage"] = "shown"
        except Exception:
            # A dead bridge cannot be told; the ledger keeps the milestone and
            # status() still surfaces it to the parent.
            pass

    # -- entries, transitions -------------------------------------------------

    def _enter_state(self, run: FactoryRun, state: _StateRun, *, from_state: str | None) -> _StateEntry:
        """Create one new entry of a state (bounded by max_entries upstream)."""
        entry = _StateEntry(index=len(state.entries))
        state.entries.append(entry)
        state.entries_used += 1
        detail = "entry state" if from_state is None else f"entered from {from_state}"
        self._event(run, "state_entry", node=state.state_id, entry=entry.index, detail=detail)
        return entry

    def _queue_settle(self, run: FactoryRun, state: _StateRun, entry: _StateEntry) -> None:
        entry.is_settle = True
        # The third element is the transition index to resume from: 0 for a
        # fresh settle, or the paused index after a max_transitions pause.
        run.pending_evaluations.append((state.state_id, entry.index, 0))

    async def _evaluate_settles(self, run: FactoryRun) -> None:
        """Evaluate every queued settle's outgoing transitions once.

        ALL transitions whose guards pass fire (fan-out is legal); a join
        transition (from is a list) fires once per source-settle completion;
        a fire enters the target unless it is out of max_entries (recorded
        as transition_blocked). Exceeding max_transitions pauses the run once
        (max_transitions_exceeded milestone, resume-able) with the settle
        left unconsumed AND the transition index where the pause landed, so
        a resume continues after the transitions that already fired instead
        of re-firing them.
        """
        while run.pending_evaluations and run.state == "running":
            state_id, entry_index, resume_from = run.pending_evaluations.pop(0)
            state = run.states[state_id]
            entry = state.entries[entry_index]
            if entry.consumed or not entry.is_settle:
                continue
            entry.consumed = True
            outputs = entry.outputs or {}
            for transition_index, transition in enumerate(run.transitions_from.get(state_id, [])):
                if transition_index < resume_from:
                    continue  # already fired before the pause; do not re-fire
                raw_from = transition["from"]
                join_signature: "frozenset[tuple[str, int]] | None" = None
                if isinstance(raw_from, list):
                    # A join fires from this settle only when every source
                    # state has a settle, and only once per source-settle
                    # combination: both sources settling in one collect
                    # batch must produce ONE entry of the target, not two.
                    sources = raw_from
                    signature_parts = []
                    for source_id in sources:
                        source_state = run.states.get(source_id)
                        latest = source_state.latest_settle() if source_state is not None else None
                        if latest is None:
                            signature_parts = None
                            break
                        signature_parts.append((source_id, latest.index))
                    if signature_parts is None:
                        continue  # a join source never settled yet; not firable
                    signature = frozenset(signature_parts)
                    # Keyed by the transition object's identity: duplicate
                    # transitions (same sources, same target) are legal
                    # machine syntax and stay independent.
                    key = (id(transition), transition["to"])
                    if run.join_fired.get(key) == signature:
                        continue  # this completion already fired (or was blocked)
                    # The signature is CLAIMED only below, when the
                    # transition actually fires or is blocked: a
                    # max_transitions pause that re-queues this transition
                    # must not leave a stale mark, or the resume would skip
                    # the join forever.
                    join_signature = (key, signature)
                else:
                    sources = [raw_from]
                    when = transition.get("when")
                    if when is not None and not _guard_passes(when, outputs):
                        continue
                target = run.states[transition["to"]]
                from_field = transition["from"]
                if target.entries_used >= target.max_entries:
                    if join_signature is not None:
                        # Blocked: this source-settle combination is consumed
                        # even though the target had no entries left.
                        run.join_fired[join_signature[0]] = join_signature[1]
                    self._event(
                        run,
                        "transition_blocked",
                        detail=(
                            f"state {target.state_id!r} is at max_entries "
                            f"{target.max_entries}; transition {from_field!r} -> {target.state_id!r} blocked"
                        ),
                        **{"from": from_field, "to": target.state_id},
                    )
                    continue
                if run.transitions_fired >= run.max_transitions and not run.max_transitions_reported:
                    run.max_transitions_reported = True
                    entry.consumed = False
                    run.pending_evaluations.insert(0, (state_id, entry_index, transition_index))
                    run.state = "paused"
                    run.pause_reason = "max_transitions exceeded"
                    await self._milestone(
                        run,
                        "max_transitions_exceeded",
                        f"max_transitions {run.max_transitions} exceeded; no new entries; "
                        f"resume with await rlm.factory.resume('{run.run_id}')",
                    )
                    return
                if join_signature is not None:
                    run.join_fired[join_signature[0]] = join_signature[1]
                run.transitions_fired += 1
                # The guard rides the fired event (and the ``last_fired``
                # edge the graph overlay reads): two guarded transitions may
                # share one from+to pair, so the guard is the only identity
                # that tells the diagram WHICH of them fired.
                when = transition.get("when")
                fired_fields: dict[str, Any] = {"from": from_field, "to": target.state_id}
                if when is not None:
                    fired_fields["when"] = copy.deepcopy(when)
                self._event(
                    run,
                    "transition_fired",
                    detail=f"{from_field!r} -> {target.state_id!r}",
                    **fired_fields,
                )
                self._enter_state(run, target, from_state=state_id)

    # -- readiness, binding, admission --------------------------------------

    async def _spawn_ready(self, run: FactoryRun, *, generation: int, allow_backoff: bool) -> list[str]:
        """Prepare ready entries and admit pending instances up to max_parallel.

        The run budget is enforced BEFORE each admission (this phase runs
        from run() and resume() too, not only the control loop): a slow
        initial admission must not keep launching instances after
        run_budget_ms expired. The run-wide child budget (max_children:
        every admission over the run's life, foreach expansions and retry
        re-spawns included) is enforced the same way — the next admission
        over it pauses the run instead of launching the child.
        Admission is also skipped while a
        rate-limit backoff deadline is outstanding. Returns the state ids
        that had at least one instance admitted here.
        """
        started: list[str] = []
        while self._loop_alive(run, generation):
            await self._prepare_ready_entries(run)
            if not self._loop_alive(run, generation):
                break
            if self._run_budget_exceeded(run):
                await self._pause_for_budget(run)
                break
            if run.admission_backoff_until is not None and self._now_fn() < run.admission_backoff_until:
                break  # the loop waits out the deadline in bounded slices
            if self._running_instance_count(run) >= run.max_parallel:
                break
            pair = self._next_pending_instance(run)
            if pair is None:
                break
            state, entry, instance = pair
            python = "python" in state.spec
            if not python and self._children_budget_exceeded(run):
                await self._pause_for_children(run)
                break
            if python:
                outcome = await self._start_python(run, state, entry, instance)
            else:
                outcome = await self._admit(run, state, entry, instance, allow_backoff=allow_backoff)
            if outcome == "admitted" and state.state_id not in started:
                started.append(state.state_id)
            if outcome == "stopped":
                break  # the run left "running" mid-admission; nothing to admit
            if outcome == "deferred":
                # A rate limit is usually global, so stop admitting in this
                # phase; the control loop waits out the deadline and retries.
                break
            # "failed": the failure policy owns the run state now; the
            # loop condition re-checks it before the next admission.
        return started

    def _loop_alive(self, run: FactoryRun, generation: int) -> bool:
        """One control-lane pass is current: the run is running AND its
        generation still owns the state (a resume bumped it)."""
        return run.state == "running" and run.loop_generation == generation

    def _run_budget_exceeded(self, run: FactoryRun) -> bool:
        if run.run_budget_ms is None or run.budget_reported:
            return False
        return (self._now_fn() - run.started_at) * 1000 > run.run_budget_ms

    async def _pause_for_budget(self, run: FactoryRun) -> None:
        """Pause the run at the budget boundary (milestone fires once).

        Children already in flight keep running; they settle normally once
        the run resumes. Resuming after the milestone is an explicit operator
        decision, so no further budget pauses fire (budget_reported)."""
        elapsed_ms = (self._now_fn() - run.started_at) * 1000
        run.state = "paused"
        run.pause_reason = "run budget exceeded"
        run.budget_reported = True
        await self._milestone(
            run,
            "budget_exceeded",
            f"run budget_ms {run.run_budget_ms} exceeded after {int(elapsed_ms)}ms; no new spawns; "
            f"resume with await rlm.factory.resume('{run.run_id}')",
        )

    def _children_budget_exceeded(self, run: FactoryRun) -> bool:
        if run.max_children_reported:
            return False
        return run.spawn_count >= run.max_children

    async def _pause_for_children(self, run: FactoryRun) -> None:
        """Pause the run at the child-budget boundary (milestone fires once).

        max_children is the TOTAL-admission budget over the run's life:
        spawn_count counts every admission, foreach expansions and retry
        re-spawns included (max_parallel bounds concurrency only, and
        max_transitions bounds transitions — neither bounds children).
        Children already in flight keep running. Resuming after the
        milestone is an explicit operator decision, so no further
        child-budget pauses fire (max_children_reported)."""
        run.state = "paused"
        run.pause_reason = "max_children exceeded"
        run.max_children_reported = True
        await self._milestone(
            run,
            "max_children_exceeded",
            f"run max_children {run.max_children} exceeded after {run.spawn_count} children; "
            f"no new spawns; resume with await rlm.factory.resume('{run.run_id}')",
        )

    async def _prepare_ready_entries(self, run: FactoryRun) -> None:
        """Bind inputs and create instances for every entry whose input
        sources have settles."""
        for state_id in run.order:
            state = run.states[state_id]
            for entry in state.entries:
                if entry.status != "pending":
                    continue
                instances, reason = self._prepare_entry(run, state, entry)
                if reason is not None:
                    await self._apply_entry_failure_policy(run, state, entry, reason)
                    if run.state != "running":
                        return
                    continue
                if instances is None:
                    continue  # an input source has not settled yet; stay pending
                entry.instances = instances
                if instances:
                    entry.status = "running"
                    self._event(
                        run, "node_ready", node=state_id, entry=entry.index,
                        detail=f"{len(instances)} instance(s) prepared",
                    )
                else:
                    entry.status = "done"
                    self._event(
                        run, "node_ready", node=state_id, entry=entry.index,
                        detail="foreach expanded to zero items; nothing to run",
                    )
                    self._queue_settle(run, state, entry)

    def _prepare_entry(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry
    ) -> "tuple[list[_NodeInstance] | None, str | None]":
        """Bind inputs, expand foreach, and render one prompt per instance
        (a python state gets one instance carrying the bound values instead).

        Returns ``(instances, None)`` on success, ``(None, None)`` while an
        input source has not settled yet (the entry stays pending), or
        ``(None, reason)`` on a binding failure. Binding failures never
        retry: a deterministic binding error would recur on every re-render,
        so the entry fails and its failure_policy applies directly.
        """
        # Raw bound values first: a python state receives them as-is, and an
        # agent state renders them into its prompt below.
        bound: dict[str, Any] = {}
        foreach = state.spec.get("foreach")
        items: list[Any] | None = None
        for inp in state.spec.get("inputs") or []:
            name, port_type, source = inp["name"], inp["type"], inp["from"]
            src_id, _, src_output = source.partition(".")
            source_state = run.states.get(src_id)
            latest = source_state.latest_settle() if source_state is not None else None
            value: Any = None
            failure: str | None = None
            if latest is not None:
                # One settled source classifies into a captured value or a
                # binding failure. An errored settle, a port whose JSON
                # capture failed, and a declared port the settle captured
                # no value for are all no-value conditions of a source
                # that HAS settled -- the dependent sees none of them as a
                # value.
                if latest.status == "error":
                    failure = f"input {name!r} from state {src_id!r} is unavailable (latest settle status 'error')"
                else:
                    outputs = latest.outputs or {}
                    output_errors = latest.output_errors or {}
                    if src_output in output_errors:
                        failure = f"input {name!r}: {output_errors[src_output]}"
                    elif src_output not in outputs:
                        failure = f"input {name!r} from state {src_id!r} has no captured output {src_output!r}"
                    else:
                        value = outputs[src_output]
            if latest is None or failure is not None:
                if inp.get("optional"):
                    # An optional input over a DIFFERENT state that has a
                    # live entry (pending or running) waits: the source is
                    # about to settle, and a sentinel here would spawn the
                    # dependent while its upstream is still running (the
                    # M3 premature-spawn class -- the children exited
                    # "waiting" and the bookkeeping counted them). The
                    # sentinel still binds for the self-input loop form and
                    # for a source with no live entry, so loop states keep
                    # re-entering before their upstream partner has RUN.
                    if latest is None and src_id != state.state_id:
                        source_state_live = source_state is not None and any(
                            other.status in ("pending", "running") for other in source_state.entries
                        )
                        if source_state_live:
                            return None, None  # wait for the in-flight source's settle
                    # Optional inputs bind a null sentinel whenever their
                    # source offers no value -- never settled, errored
                    # settle, or a settled source that captured nothing
                    # for the port -- so loop states can re-enter before
                    # their upstream partner has run and after it failed
                    # or produced nothing usable (a compiled dag never
                    # sets optional: its input edges are transitions, so
                    # the wait-for-the-source semantics stay V1-exact).
                    # Only a REQUIRED input over a settled-but-valueless
                    # source fails the dependent: the guard-less
                    # transition still fires from the error settle, and
                    # the authoring reference pins the required form as
                    # the failing one. The foreach.over input is the one
                    # optional that cannot bind a sentinel: expansion
                    # would hit "did not resolve its over input" -- a
                    # hard failure where the required form only waits --
                    # so a value-less optional over expands to zero items
                    # (the same done-with-no-instances path as a settled
                    # empty list) and a later re-entry binds the real
                    # list.
                    if foreach is not None and foreach.get("over") == name:
                        items = []
                        continue
                    bound[name] = None
                    continue
                if latest is None:
                    return None, None  # wait for the source's first settle
                return None, failure
            if port_type == "text":
                bound[name] = value if isinstance(value, str) else json.dumps(value)
                continue
            if foreach is not None and foreach.get("over") == name:
                if not isinstance(value, list):
                    return None, f"foreach.over input {name!r} is not a JSON list"
                items = value
                continue
            bound[name] = value
        if "python" in state.spec:
            instance = _NodeInstance(index=state.instance_counter, prompt="", inputs=bound)
            state.instance_counter += 1
            return [instance], None
        # The prompt form of a bound value: json inputs as JSON text (a
        # missing optional one reads "null"), text inputs verbatim (a
        # missing optional one reads "None").
        port_types = {inp["name"]: inp["type"] for inp in state.spec.get("inputs") or []}
        values = {
            name: json.dumps(value) if port_types[name] == "json" else ("None" if value is None else value)
            for name, value in bound.items()
        }
        if foreach is None:
            assert state.prompt_template is not None
            instance = _NodeInstance(index=state.instance_counter, prompt=_render_prompt(state.prompt_template, values))
            state.instance_counter += 1
            return [instance], None
        if items is None:
            return None, "foreach entry did not resolve its over input"
        instances = []
        for item in items[: foreach["max"]]:
            instance_value = item if isinstance(item, str) else json.dumps(item)
            instances.append(
                _NodeInstance(
                    index=state.instance_counter + len(instances),
                    prompt=_render_prompt(state.prompt_template, {**values, foreach["over"]: instance_value}),
                )
            )
        state.instance_counter += len(instances)
        return instances, None

    def _next_pending_instance(self, run: FactoryRun) -> "tuple[_StateRun, _StateEntry, _NodeInstance] | None":
        # Pending instances are admitted ONLY for running entries: a foreach
        # entry that already failed (continue/escalate) must never run its
        # queued siblings -- that would spend max_parallel slots on child
        # work for an entry that is already terminal.
        for state_id in run.order:
            state = run.states[state_id]
            for entry in state.entries:
                if entry.status != "running":
                    continue
                for instance in entry.instances:
                    if instance.status == "pending":
                        return state, entry, instance
        return None

    async def _admit(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, instance: _NodeInstance, *, allow_backoff: bool
    ) -> str:
        """Spawn one instance. Returns "admitted", "deferred", "failed", or
        "stopped".

        Rate-limited admissions never sleep inside this call: the loop path
        records an exponential backoff deadline on the run (doubling delays
        capped at 60s) and defers; the control loop waits out the deadline
        in bounded slices capped at the collect poll timeout, so children
        keep being collected and budgets keep being checked while admission
        backs off -- a rate-limit retry never blocks the sole control lane
        (a blocking backoff starved collection for the whole sleep). In the
        admission phase (``allow_backoff=False``, run()/resume()) a rate
        limit defers without recording a deadline: the loop's own retry
        records it. At most ``BACKOFF_MAX_ATTEMPTS`` consecutive rate-limited
        admissions of one instance fail the node through its failure_policy;
        a successful admission resets the streak. Any other admission error
        fails the entry immediately.

        Every await re-checks the run state: a spawn that lands after
        ``stop()`` is retracted (deleted and cancelled) instead of
        registered running.
        """
        from .. import _spawn

        instance.attempt += 1
        child_name = _spawn_label(state.name, run.run_id, state.state_id, instance.index, instance.attempt)
        try:
            handle = await _spawn(
                instance.prompt,
                name=child_name,
                model=state.model,
                thinking=state.thinking,
                factory={"runId": run.run_id, "specId": run.spec_id, "stateId": state.state_id},
            )
        except RuntimeError as exc:
            last_error = str(exc)
            if _is_rate_limit_error(last_error):
                if allow_backoff:
                    instance.rate_limit_streak += 1
                    if instance.rate_limit_streak >= BACKOFF_MAX_ATTEMPTS:
                        await self._apply_instance_failure(
                            run, state, entry, instance, f"spawn admission failed: {last_error}", retry=False
                        )
                        return "failed"
                    delay = min(
                        BACKOFF_BASE_SECONDS * (2 ** (instance.rate_limit_streak - 1)),
                        BACKOFF_CAP_SECONDS,
                    )
                    deadline = self._now_fn() + delay
                    if run.admission_backoff_until is None or deadline > run.admission_backoff_until:
                        run.admission_backoff_until = deadline
                    self._event(
                        run,
                        "spawn_backoff",
                        node=state.state_id,
                        entry=entry.index,
                        instance=instance.index,
                        detail=f"rate limited; retrying in {delay:g}s",
                    )
                else:
                    self._event(
                        run,
                        "spawn_deferred",
                        node=state.state_id,
                        entry=entry.index,
                        instance=instance.index,
                        detail=f"rate limited at admission: {last_error}",
                    )
                return "deferred"
            await self._apply_instance_failure(
                run, state, entry, instance, f"spawn admission failed: {last_error}", retry=False
            )
            return "failed"
        if run.state != "running":
            # stop() ran while the spawn was in flight: its cancellation
            # pass could not see this child yet, so retract it here or it
            # would outlive the stopped run under the supervisor.
            instance.child_id = handle.rlm_child_id
            await self._retract_admission(run, state, entry, instance)
            return "stopped"
        instance.child_id = handle.rlm_child_id
        instance.spawned_at = self._now_fn()
        instance.status = "running"
        instance.rate_limit_streak = 0
        run.spawn_count += 1
        self._event(
            run,
            "spawned",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            attempt=instance.attempt,
            child=handle.rlm_child_id,
            name=child_name,
        )
        return "admitted"

    async def _start_python(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, instance: _NodeInstance
    ) -> str:
        """Start one python state call. Returns "admitted", "failed", or
        "stopped" like ``_admit``. The call holds a max_parallel slot but is
        no child: it never counts toward ``max_children``."""
        instance.attempt += 1
        try:
            process = await _PythonProcess.start(state.spec["python"], instance.inputs)
        except OSError as exc:
            await self._apply_instance_failure(
                run, state, entry, instance, f"python state could not start: {exc}", retry=False
            )
            return "failed"
        if run.state != "running":
            # stop() ran while the process was starting; its pass could not see it.
            await process.stop()
            instance.status = "cancelled"
            self._event(run, "cancelled", node=state.state_id, entry=entry.index, instance=instance.index)
            return "stopped"
        instance.process = process
        instance.spawned_at = self._now_fn()
        instance.deadline = instance.spawned_at + self._python_limit_ms(run, state) / 1000
        instance.status = "running"
        self._event(
            run,
            "started",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            attempt=instance.attempt,
        )
        return "admitted"

    def _python_limit_ms(self, run: FactoryRun, state: _StateRun) -> int:
        """A python call's time limit: the state's budget_ms, else the run's,
        else the default."""
        return state.spec.get("budget_ms") or run.run_budget_ms or PYTHON_STATE_TIMEOUT_MS_DEFAULT

    async def _wait_python(self, calls: list[_NodeInstance]) -> None:
        """Wait for the first python call to exit, bounded by the nearest
        time limit and the collect poll timeout."""
        import asyncio

        nearest = min(instance.deadline for instance in calls)
        timeout = min(max(nearest - self._now_fn(), 0.0), POLL_TIMEOUT_MS / 1000)
        waits = [asyncio.ensure_future(instance.process.proc.wait()) for instance in calls]
        _, pending = await asyncio.wait(waits, timeout=timeout, return_when=asyncio.FIRST_COMPLETED)
        for wait in pending:
            wait.cancel()

    async def _apply_python_exit(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, instance: _NodeInstance
    ) -> None:
        """Settle one python call that exited or ran past its time limit."""
        process = instance.process
        assert process is not None and instance.spawned_at is not None
        # Claimed before any await, like _cancel_running claims a child.
        instance.process = None
        instance.duration_ms = int((self._now_fn() - instance.spawned_at) * 1000)
        if process.proc.returncode is None:
            # Past its time limit: the limit is spent, so no retry.
            await process.stop()
            await self._apply_instance_failure(
                run,
                state,
                entry,
                instance,
                f"python state time limit {self._python_limit_ms(run, state)}ms exceeded",
                retry=False,
            )
            return
        stdout, stderr = process.finish()
        run.settle_count += 1
        returncode = process.proc.returncode
        if returncode != 0:
            detail = f": {stderr}" if stderr else ""
            await self._apply_instance_failure(
                run, state, entry, instance, f"python state exited with code {returncode}{detail}", retry=True
            )
            return
        outputs = _python_outputs(state.spec, stdout)
        if isinstance(outputs, str):
            await self._apply_instance_failure(run, state, entry, instance, outputs, retry=True)
            return
        instance.status = "done"
        instance.answer = json.dumps(outputs, separators=(",", ":"))[:ANSWER_BINDING_CAP]
        self._event(
            run,
            "settled",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            status="done",
            duration_ms=instance.duration_ms,
        )
        self._event(
            run,
            "answer_captured",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            answer=instance.answer[:ANSWER_CAPTURE_CAP],
            stage="arrived",
        )
        entry.answer = instance.answer
        entry.outputs = outputs
        entry.output_errors = {}
        entry.status = "done"
        self._queue_settle(run, state, entry)

    # -- settlement, retries, policies ---------------------------------------

    async def _apply_settlement(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, instance: _NodeInstance, result: Any
    ) -> None:
        if instance.status != "running":
            return  # cancelled (stop/fail_fast) while the collect was in flight
        if result.status == "error" and _is_infra_error(result.error or ""):
            # A worker death or a lost supervisor link is infra, not the
            # task's failure: the executor verifies it itself (a short
            # quiet period, then one re-read through the supervisor)
            # instead of failing the entry on the first error row and
            # flagging the parent to do the verifying.
            fresh = await self._recheck_infra_death(instance, result)
            if fresh is None:
                return  # a stop/fail_fast pass claimed it, or the worker answered
            result = fresh
            if (
                entry.status == "running"
                and not instance.infra_respawned
                and result.status == "error"
                and _is_infra_error(result.error or "")
            ):
                await self._respawn_infra_dead(run, state, entry, instance, result)
                return
            # otherwise: a second verified death (or an entry a sibling
            # failed first) takes the normal retries/policy path below
        instance.duration_ms = result.duration_ms
        instance.tool_uses = result.tool_use_count or 0
        run.settle_count += 1
        run.tool_use_total += instance.tool_uses
        child_reason: str | None = None
        if result.status == "error":
            child_reason = result.error or f"child settled with status {result.status!r}"
        elif result.status == "cancelled":
            child_reason = "child was cancelled"
        elif result.status != "done":
            child_reason = f"child settled with unexpected status {result.status!r}"
        if child_reason is not None:
            # The exit capture (the M4 class): an exited child's last
            # assistant text — whatever the exit envelope carried — is a
            # PROVISIONAL answer. The child may have finished its work and
            # died without reporting; the answer is preserved on the
            # instance and the state reads needs-verify instead of silently
            # counting the exit as settled work.
            exit_answer = (
                (result.answer_text or result.answer_preview or "")[:ANSWER_BINDING_CAP] or None
            )
            if exit_answer:
                instance.answer = exit_answer
                instance.provisional = True
                instance.capture_failed = False  # the preserved text is an exit now
            # Child failures retry (same rendered prompt, attempts+1) while
            # attempts remain; then the entry failure_policy applies.
            await self._apply_instance_failure(run, state, entry, instance, child_reason, retry=True)
            return
        budget_ms = state.spec.get("budget_ms")
        if budget_ms is not None and instance.spawned_at is not None:
            elapsed_ms = (self._now_fn() - instance.spawned_at) * 1000
            if elapsed_ms > budget_ms:
                # Wall-clock budget (admission to settlement) exceeded: the
                # budget is spent, so no retry; the failure_policy applies.
                await self._apply_instance_failure(
                    run,
                    state,
                    entry,
                    instance,
                    f"state budget_ms {budget_ms} exceeded ({int(elapsed_ms)}ms from admission to settlement)",
                    retry=False,
                )
                return
        instance.status = "done"
        # The binding lane first: the collect envelope's full final answer
        # keeps the whole fenced JSON; the 160-character roster preview is
        # the fallback (older hosts, a capture that raced a worker
        # teardown). Both are capped locally at ANSWER_BINDING_CAP.
        instance.answer = (
            (result.answer_text or result.answer_preview or "")[:ANSWER_BINDING_CAP] or None
        )
        instance.provisional = False  # a real settle supersedes any exit capture
        instance.capture_failed = False
        self._event(
            run,
            "settled",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            status="done",
            duration_ms=instance.duration_ms,
        )
        if instance.answer:
            self._event(
                run,
                "answer_captured",
                node=state.state_id,
                entry=entry.index,
                instance=instance.index,
                answer=instance.answer[:ANSWER_CAPTURE_CAP],
                stage="arrived",
            )
        if entry.status == "running" and entry.instances and all(i.status == "done" for i in entry.instances):
            entry.answer = self._entry_answer(entry)
            capture_failure = await self._capture_outputs(run, state, entry)
            if entry.status != "running":
                return  # a stop()/fail_fast pass claimed the entry mid-capture
            if capture_failure is not None:
                # A declared output that never bound after the capture
                # retry is the producing entry's task failure, not a silent
                # valueless settle: no settle is queued (a dependent never
                # enters on an unbound required input), retries then
                # failure_policy apply, and the answer stays provisional
                # for needs_verify if the entry fails permanently.
                instance.provisional = True
                instance.capture_failed = True
                await self._apply_instance_failure(
                    run, state, entry, instance, capture_failure, retry=True
                )
                return
            entry.status = "done"
            self._queue_settle(run, state, entry)

    async def _recheck_infra_death(self, instance: _NodeInstance, result: Any) -> Any:
        """Liveness-verify one infra-flavoured error settle before it is
        applied.

        The supervisor reports a dead worker as a one-shot error settle, so
        the executor re-reads the worker after a short quiet period instead
        of trusting the first row. Returns the fresh result to apply -- a
        settle that landed meanwhile supersedes the error, and the same
        error read back means the death is verified -- or ``None`` when a
        concurrent pass (stop(), fail_fast) claimed the instance or the
        worker answered alive (the loop keeps collecting it).
        """
        from .. import collect

        child_id = instance.child_id
        await self._sleep_fn(INFRA_VERIFY_QUIET_SECONDS)
        if instance.status != "running" or instance.child_id != child_id:
            return None  # a stop, fail_fast, or resumed lane claimed the instance
        results = await collect([child_id], timeout_ms=0)
        if instance.status != "running" or instance.child_id != child_id:
            return None
        row = next((r for r in results if r.rlm_child_id == child_id), None)
        if row is not None and not row.settled:
            return None  # the worker answered: alive, keep collecting it
        # No fresh row at all means the child vanished from the supervisor
        # (a hand delete): as dead as the error said, so the original
        # settle applies through the normal failure path.
        return row or result

    async def _respawn_infra_dead(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, instance: _NodeInstance, result: Any
    ) -> None:
        """Re-spawn one worker the executor verified dead, free of charge.

        Infra is not the task's failure: the dead attempt counts as a
        settle (its ledger row keeps the error), but the instance is
        re-queued with the same rendered prompt -- spending neither a
        ``retries`` slot nor a fresh ``max_entries`` entry -- and the dead
        attempt's exit text is dropped, so no needs-verify mark is raised
        for work the respawn redoes. ``infra_respawned`` keeps this to ONE
        free respawn; a second verified death falls through to the normal
        retries/failure_policy path.
        """
        from .. import delete_subagent

        old_child = instance.child_id or ""
        # The worker may be alive-but-unreachable rather than dead: retire
        # it so the respawn cannot run beside its zombie in the same
        # worktree. Best-effort and bounded — the host's delete kills under
        # the daemon's own timeout, the rest is registry bookkeeping — so
        # an already-gone child or a dead bridge must not wedge the
        # respawn; the supervisor-side zombie sweep this pairs with lands
        # in PR 2 of the [factory] group.
        try:
            await delete_subagent(old_child)
        except Exception:
            pass
        if instance.status != "running" or run.state not in ("running", "paused"):
            return  # a stop()/fail_fast pass claimed the instance mid-delete
        # A sibling may have paused the run in this same collect batch.
        # Preserve the verified death as pending; resume admits it for free
        # instead of collecting the deleted child again.
        instance.duration_ms = result.duration_ms
        instance.tool_uses = result.tool_use_count or 0
        run.settle_count += 1
        run.tool_use_total += instance.tool_uses
        instance.infra_respawned = True
        instance.retry_base += 1
        instance.status = "pending"
        instance.error = None
        instance.answer = None
        instance.provisional = False
        instance.capture_failed = False
        reason = result.error or "child worker unreachable"
        self._event(
            run,
            "settled",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            status="error",
            error=reason,
            duration_ms=instance.duration_ms,
        )
        self._event(
            run,
            "infra_respawn",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            detail=(
                f"worker verified dead ({reason}); re-spawning the same rendered prompt "
                "once (no retry, no max_entries)"
            ),
        )

    def _entry_answer(self, entry: _StateEntry) -> str | None:
        """Captured answer for binding: one preview, or all instances joined."""
        answers = [instance.answer for instance in entry.instances if instance.status == "done" and instance.answer]
        if not answers:
            return None
        return "\n\n".join(answers)

    def _capture_ports(self, state: _StateRun, entry: _StateEntry) -> None:
        """Capture the state's declared output ports from the entry's answer.

        Text ports keep the captured string; json ports parse as in V1
        binding, with the parse error recorded on the settle so a reader
        (guard or input binding) fails deterministically instead of
        re-parsing. A capture cut at the binding cap names the size and the
        cap in the parse error.
        """
        outputs: dict[str, Any] = {}
        errors: dict[str, str] = {}
        truncated_at = (
            len(entry.answer) if entry.answer is not None and len(entry.answer) >= ANSWER_BINDING_CAP else None
        )
        for out in state.spec.get("outputs") or []:
            name, port_type = out.get("name"), out.get("type")
            if port_type == "text":
                if entry.answer is not None:
                    outputs[name] = entry.answer
                continue
            if entry.answer is None:
                continue
            parsed, error = _parse_json_output(entry.answer, name, truncated_at=truncated_at)
            if error is None:
                outputs[name] = parsed
            else:
                errors[name] = error
        entry.outputs = outputs
        entry.output_errors = errors

    async def _capture_outputs(self, run: FactoryRun, state: _StateRun, entry: _StateEntry) -> str | None:
        """Capture the settle's outputs, retrying the capture once.

        A settle can race the child's answer capture on the host side (a
        ``None`` answer recovers on a later refresh), and a declared port
        that binds no value from the first capture is exactly the M2
        silent-failure class: the downstream would run on nothing. When a
        declared output binds no value, the settled children are
        refreshed in one bounded capture window (a settled child keeps its
        result until deleted; missing text waits for the worker hand-off),
        and the capture re-runs over the refreshed answers; a port that
        still binds nothing records a deterministic capture failure in the
        ledger (``output_capture_failed``) and fails the entry -- its
        joined port errors return as the task-failure reason, ``None``
        when every declared port bound a value.
        """
        self._capture_ports(state, entry)
        declared = state.spec.get("outputs") or []
        # Presence, not truthiness: a port that parsed as JSON null is a
        # captured value (a downstream binding reads null from it), so the
        # retry condition and the failure report check the KEY, never the
        # value — a null output never reads as unbound.
        if not declared or not any(
            out.get("name") not in (entry.outputs or {}) for out in declared
        ):
            return None  # every declared port bound a value
        refreshed = await self._refresh_entry_answers(run, state, entry)
        if refreshed:
            self._capture_ports(state, entry)
        failures = []
        for out in declared:
            name = out.get("name")
            error = (entry.output_errors or {}).get(name)
            if error is None and name not in (entry.outputs or {}):
                error = f"output {name!r} captured no value from the upstream answer"
            if error is not None:
                self._event(
                    run,
                    "output_capture_failed",
                    node=state.state_id,
                    entry=entry.index,
                    port=name,
                    error=error,
                    detail=f"output {name!r} did not bind after one capture retry",
                )
                failures.append(error)
        return "; ".join(failures) or None

    async def _refresh_entry_answers(self, run: FactoryRun, state: _StateRun, entry: _StateEntry) -> bool:
        """Refresh settled answers, waiting one bounded poll window for a
        missing hand-off. Returns whether any answer changed."""
        from .. import collect

        child_ids = [
            instance.child_id
            for instance in entry.instances
            if instance.child_id is not None and instance.status == "done"
        ]
        if not child_ids:
            return False
        # An idle worker may expose its settle before handing off its final
        # assistant text. Give that missing capture one bounded poll window;
        # existing nonempty (but invalid) output still gets only one refresh.
        deadline = self._now_fn() + POLL_TIMEOUT_MS / 1000
        changed = False
        while entry.status == "running":
            try:
                results = await collect(child_ids, timeout_ms=0)
            except Exception as exc:
                self._event(
                    run,
                    "output_capture_failed",
                    node=state.state_id,
                    entry=entry.index,
                    error=f"capture retry could not re-collect the settled children: {exc}",
                    detail="the first capture stands",
                )
                return changed
            if entry.status != "running":
                return changed  # stop/fail_fast claimed the entry during collect
            by_child = {result.rlm_child_id: result for result in results}
            for instance in entry.instances:
                result = by_child.get(instance.child_id or "")
                if result is None:
                    continue
                answer = (result.answer_text or result.answer_preview or "")[:ANSWER_BINDING_CAP] or None
                if answer and (instance.answer is None or len(answer) > len(instance.answer)):
                    instance.answer = answer
                    changed = True
            if changed:
                entry.answer = self._entry_answer(entry)
            missing = any(
                instance.status == "done" and instance.child_id is not None and not instance.answer
                for instance in entry.instances
            )
            remaining = deadline - self._now_fn()
            if not missing or remaining <= 0:
                return changed
            await self._sleep_fn(min(0.05, remaining))
        return changed

    async def _apply_instance_failure(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, instance: _NodeInstance, reason: str, *, retry: bool
    ) -> None:
        instance.status = "error"
        instance.error = reason
        self._event(
            run,
            "settled",
            node=state.state_id,
            entry=entry.index,
            instance=instance.index,
            status="error",
            error=reason,
            duration_ms=instance.duration_ms,
        )
        retries = state.spec.get("retries", NODE_RETRIES_DEFAULT)
        # A retry is only queued when the entry can re-admit it: a foreach
        # sibling failing with retries left after its entry already went
        # terminal (a sibling failed it permanently first) would otherwise
        # sit pending forever -- _next_pending_instance serves running
        # entries only, while _run_complete and the stall detector both
        # count the pending instance as in-flight, so the control loop
        # would never finish the run. The failed instance settles as an
        # error instead; the policy call below is a no-op on a terminal
        # entry. ``attempt - retry_base`` charges only the admissions
        # since the last budget reset: an infra respawn and a resume's
        # re-admission restart the declared retries without zeroing the
        # spawn counter the labels count on.
        if (
            retry
            and instance.attempt - instance.retry_base <= retries
            and entry.status == "running"
        ):
            instance.status = "pending"
            instance.error = None
            self._event(
                run,
                "retry",
                node=state.state_id,
                entry=entry.index,
                instance=instance.index,
                detail=f"attempt {instance.attempt} failed; re-spawning (retries {retries})",
            )
            return
        # The instance failed permanently, so the entry fails NOW. A foreach
        # entry does not wait for its remaining instances: without this, a
        # failure that settles before its siblings leaves the entry stuck in
        # running with every instance terminal, and fail_fast could never
        # cancel in-flight siblings. The policy guard makes the second and
        # later permanent failures no-ops.
        await self._apply_entry_failure_policy(run, state, entry, reason)

    async def _apply_entry_failure_policy(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, reason: str
    ) -> None:
        # The verify mark is oversight, not failure-policy bookkeeping: a
        # later foreach sibling can exit with a provisional answer AFTER
        # the entry already went terminal (a sibling failed it first), so
        # the check runs BEFORE the terminal guard -- the guard would
        # otherwise swallow the late exit's signal, leaving the captured
        # answer invisible in every needs_verify surface.
        # entry.needs_verify keeps the mark and its event one-shot per entry.
        if not entry.needs_verify and any(
            instance.provisional and instance.answer for instance in entry.instances
        ):
            # An exit with a provisional answer is distinguishable from
            # completed work only through the verify mark: the entry keeps
            # its error verdict, but the preserved answer and the
            # status-level needs_verify signal hand the operator the
            # revival-race decision instead of a silent drop.
            entry.needs_verify = True
            # The detail names what the mark preserves: a settle whose
            # declared output never bound, a respawned worker's last words
            # after its own death, or a plain child exit. The capture mark
            # is checked first: ``infra_respawned`` outlives its respawn,
            # so a respawned attempt that later settles and fails capture
            # preserves the capture's provenance, not the old death's.
            respawned = any(instance.infra_respawned for instance in entry.instances)
            capture_failed = any(instance.capture_failed for instance in entry.instances)
            if capture_failed:
                detail = (
                    "output capture failed; the settled answer is preserved as a "
                    "provisional answer - fix the declared output or verify by hand"
                )
            elif respawned:
                detail = (
                    "worker verified dead by the executor after its automatic respawn; "
                    "last assistant text preserved as a provisional answer"
                )
            else:
                detail = "child exit captured a provisional answer - verify the remote state"
            self._event(run, "needs_verify", node=state.state_id, entry=entry.index, detail=detail)
        if entry.status in TERMINAL_ENTRY_STATUSES:
            return  # the policy already ran for this entry
        policy = state.spec.get("failure_policy", RUN_FAILURE_POLICY_DEFAULT)
        entry.status = "error"
        entry.error = reason
        state.error = reason
        run.last_error = f"state {state.state_id!r} failed: {reason}"
        self._event(run, "node_error", node=state.state_id, entry=entry.index, error=reason, detail=f"failure_policy {policy}")
        # The entry is terminal: its prepared-but-never-admitted instances
        # (a foreach queue behind max_parallel, or a rate-limit deferral)
        # can never run now, so mark them cancelled with their own ledger
        # event instead of leaving them pending forever.
        for instance in entry.instances:
            if instance.status == "pending":
                instance.status = "cancelled"
                self._event(
                    run,
                    "cancelled",
                    node=state.state_id,
                    entry=entry.index,
                    instance=instance.index,
                    detail="entry failed before admission",
                )
        if policy != "escalate":
            # The failed entry settles: guard-less transitions (the compiled
            # dag's depends_on edges) fire from error settles so dependents
            # run. Escalate instead HOLDS the failed entry unsettled -- the
            # pause lands before the failure propagates, no downstream entry
            # budget is spent on it, and resume() re-admits the entry as a
            # fresh attempt.
            self._queue_settle(run, state, entry)
        if run.state != "running":
            # stop() (or another transition) owns the run state now; keep the
            # entry's error but do not overwrite the final state.
            return
        if policy == "fail_fast":
            await self._halt_nonterminal(run, "run failed (fail_fast)")
            if run.state != "running":
                return  # stop() landed during the cancellations; it wins
            cancelled_children = sum(
                1
                for other in run.states.values()
                for other_entry in other.entries
                for i in other_entry.instances
                if i.status == "cancelled"
            )
            run.state = "failed"
            await self._milestone(
                run,
                "failed",
                f"state {state.state_id} failed: {reason}; cancelled {cancelled_children} in-flight child(ren)",
                node=state.state_id,
            )
        elif policy == "continue":
            pass  # the entry stays error; dependents see the error settle at binding
        else:  # escalate (default)
            run.state = "paused"
            run.pause_reason = reason
            await self._milestone(
                run,
                "paused",
                f"state {state.state_id} failed: {reason}; resume with await rlm.factory.resume('{run.run_id}') "
                "to re-admit the failed entry as a fresh attempt",
                node=state.state_id,
            )

    async def _halt_nonterminal(self, run: FactoryRun, reason: str) -> list[str]:
        """Delete every running child and cancel every non-terminal entry;
        never-entered states are marked cancelled.

        A state participates when ANY entry is non-terminal, not only the
        latest one: a re-entered state can keep an earlier entry in flight
        while its latest entry settled, and that entry must be cancelled too
        (state.status reports the latest entry only).
        """
        stopped = [
            state_id
            for state_id in run.order
            if any(entry.status in ("pending", "running") for entry in run.states[state_id].entries)
            or (not run.states[state_id].entries and run.states[state_id].status == "pending")
        ]
        await self._cancel_running(run)
        for state_id in stopped:
            state = run.states[state_id]
            if any(entry.status in ("pending", "running") for entry in state.entries) or not state.entries:
                state.cancelled = True
                for entry in state.entries:
                    if entry.status in ("pending", "running"):
                        entry.status = "cancelled"
                        self._event(run, "node_cancelled", node=state_id, entry=entry.index, detail=reason)
                        for instance in entry.instances:
                            if instance.status == "pending":
                                # Prepared but never admitted (or still in
                                # flight inside _admit): the cancelled entry
                                # owns it, so it reads cancelled, not pending,
                                # in the stopped/failed ledger.
                                instance.status = "cancelled"
                                self._event(
                                    run,
                                    "cancelled",
                                    node=state_id,
                                    entry=entry.index,
                                    instance=instance.index,
                                    detail="cancelled before admission",
                                )
        return stopped

    async def _retract_admission(
        self, run: FactoryRun, state: _StateRun, entry: _StateEntry, instance: _NodeInstance
    ) -> None:
        """Cancel an admission that landed after the run left "running".

        ``stop()`` cancels every child it can see before it returns; a spawn
        that was still in flight during that pass is invisible to it, so the
        just-returned child is deleted here and the instance is marked
        cancelled instead of registered running. Without this the child
        would keep running under the supervisor after a "stopped" run.
        """
        from .. import delete_subagent

        child_id = instance.child_id or ""
        try:
            await delete_subagent(child_id)
        except Exception as exc:
            self._event(run, "cancel_failed", node=state.state_id, entry=entry.index, instance=instance.index, child=child_id, error=str(exc))
            # The slot is released either way, so the ledger must record the
            # cancellation next to the failure (the eval replay checker keys
            # off cancelled events, and the instance below reads cancelled).
            self._event(run, "cancelled", node=state.state_id, entry=entry.index, instance=instance.index, child=child_id, detail="slot released despite the failed delete")
        else:
            self._event(run, "cancelled", node=state.state_id, entry=entry.index, instance=instance.index, child=child_id)
        # The child is supervisor-owned; a failed delete leaves it running
        # there, but the executor treats its slot as released.
        instance.status = "cancelled"

    async def _cancel_python(self, run: FactoryRun) -> None:
        """Stop executor-owned calls when the run stops or its control lane fails."""
        for state_id in run.order:
            state = run.states[state_id]
            for entry in state.entries:
                for instance in entry.instances:
                    if instance.status == "running" and instance.process is not None:
                        process, instance.process = instance.process, None
                        instance.status = "cancelled"
                        if entry.status == "running":
                            entry.status = "cancelled"
                        await process.stop()
                        self._event(run, "cancelled", node=state_id, entry=entry.index, instance=instance.index)

    async def _cancel_running(self, run: FactoryRun) -> None:
        from .. import delete_subagent

        await self._cancel_python(run)
        for state_id in run.order:
            state = run.states[state_id]
            for entry in state.entries:
                for instance in entry.instances:
                    if instance.status != "running" or instance.child_id is None:
                        continue
                    child_id = instance.child_id
                    # Claim the instance BEFORE the await: a concurrent
                    # cancellation pass (stop() racing fail_fast's cascade, or a
                    # repeated stop) must never issue a duplicate delete for a
                    # child this pass already owns. A failed delete still
                    # releases the slot, so the terminal status is the same
                    # either way, and a settle landing inside the delete window
                    # is dropped instead of applying to a child being torn down.
                    instance.status = "cancelled"
                    try:
                        await delete_subagent(child_id)
                    except Exception as exc:
                        self._event(run, "cancel_failed", node=state_id, entry=entry.index, instance=instance.index, child=child_id, error=str(exc))
                        # The slot is released either way, so the ledger also
                        # records the cancellation next to the failure (the
                        # eval replay checker keys off cancelled events, and
                        # the instance above already reads cancelled).
                        self._event(run, "cancelled", node=state_id, entry=entry.index, instance=instance.index, child=child_id, detail="slot released despite the failed delete")
                    else:
                        self._event(run, "cancelled", node=state_id, entry=entry.index, instance=instance.index, child=child_id)
                    # The child is supervisor-owned; a failed delete leaves it
                    # running there, but the executor treats its slot as released.

    # -- completion ----------------------------------------------------------

    def _run_complete(self, run: FactoryRun) -> bool:
        """Quiescence: no unevaluated settle, no entry in flight, and no
        instance still queued for admission or awaiting settlement.

        The INSTANCE layer matters too: a failed foreach entry whose
        siblings are still running (continue policy) is terminal at the
        entry layer, but the run is not quiescent until those children
        settle -- finalizing earlier orphaned them under the supervisor
        with no collector. Admitted resident instances are the one
        exception: they stay alive under the parent session until
        rlm.factory.stop() or session teardown, so a resident entry's
        running instances never block completion -- but its still-queued
        (pending) instances do: the admission queue must drain before the
        run can end, or a resident left pending by max_parallel was
        misreported as quiescent and never admitted."""
        if run.pending_evaluations:
            return False
        for state in run.states.values():
            resident = state.lifecycle == "resident"
            for entry in state.entries:
                if entry.status in ("pending", "running"):
                    if not (resident and entry.status == "running"):
                        return False
                for instance in entry.instances:
                    if instance.status == "pending":
                        return False
                    if instance.status == "running" and not (resident and entry.status == "running"):
                        return False
        return True

    async def _finalize(self, run: FactoryRun) -> None:
        if run.state != "running":
            return  # stop() or a failure policy owns the final state
        errors = [
            state
            for state in run.states.values()
            if any(entry.status == "error" for entry in state.entries)
        ]
        if errors:
            run.state = "failed"
            await self._milestone(
                run,
                "failed",
                "completed with state error(s): " + ", ".join(state.state_id for state in errors),
            )
            return
        run.state = "done"
        residents = [
            state
            for state in run.states.values()
            if state.lifecycle == "resident"
            and any(entry.status == "running" for entry in state.entries)
        ]
        detail = f"run complete: {len(run.states)} state(s), {run.transitions_fired} transition(s) fired"
        if residents:
            detail += f"; {len(residents)} resident state(s) still running (stop with await rlm.factory.stop('{run.run_id}'))"
        await self._milestone(run, "finished", detail)

    # -- control loop --------------------------------------------------------

    def _start_loop(self, run: FactoryRun) -> None:
        # Called only from run()/resume(), both awaited inside a running
        # asyncio loop, so get_running_loop() always finds it.
        import asyncio

        run.task = asyncio.get_running_loop().create_task(
            self._control_loop(run, run.loop_generation)
        )

    async def _control_loop(self, run: FactoryRun, generation: int) -> None:
        import asyncio

        try:
            await self._loop_body(run, generation)
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            # A dead bridge or host failure must not wedge the run silently;
            # children stay alive under the supervisor either way. A stop()
            # that landed concurrently keeps ownership of the final state.
            self._event(run, "executor_error", error=f"{type(exc).__name__}: {exc}")
            if run.state == "running":
                run.state = "failed"
                # Child agents remain supervisor-owned; these subprocesses
                # have no owner or deadline enforcer after this lane exits.
                await self._cancel_python(run)
                try:
                    await self._milestone(run, "failed", f"executor error: {exc}")
                except Exception:
                    pass

    async def _loop_body(self, run: FactoryRun, generation: int) -> None:
        import asyncio

        from .. import collect

        # The generation re-checks after every await are the resume-race
        # fix: a resume() that lands while this task is suspended at an
        # await (an in-flight collect or milestone) bumps the generation,
        # so this task exits at its next check instead of continuing as a
        # second concurrent control loop.
        while self._loop_alive(run, generation):
            in_flight = [
                (run.states[state_id], entry, instance)
                for state_id in run.order
                for entry in run.states[state_id].entries
                for instance in entry.instances
                if instance.status == "running"
            ]
            children = [item for item in in_flight if item[2].child_id is not None]
            python_calls = [item for item in in_flight if item[2].process is not None]
            if children:
                # A child poll must not postpone a concurrent Python call's deadline.
                timeout_ms = POLL_TIMEOUT_MS
                if python_calls:
                    nearest = min(instance.deadline for _, _, instance in python_calls)
                    timeout_ms = min(timeout_ms, max(0, math.ceil((nearest - self._now_fn()) * 1000)))
                results = await collect(
                    [instance.child_id for _, _, instance in children], timeout_ms=timeout_ms
                )
                settled = {entry.rlm_child_id: entry for entry in results if entry.settled}
                for state, entry, instance in children:
                    # A GENERATION bump mid-batch drops this collect's
                    # results: the resumed loop re-collects the children
                    # (they stay running supervisor-side), so no settle is
                    # applied by two lanes. A pause or stop that this very
                    # batch triggered does NOT drop the rest of the batch:
                    # the old design (and its tests) finish applying the
                    # batch's settlements, and a policy pause must not
                    # strand the siblings' statuses.
                    if run.loop_generation != generation:
                        return
                    result = settled.get(instance.child_id or "")
                    if result is not None:
                        await self._apply_settlement(run, state, entry, instance, result)
            elif python_calls:
                await self._wait_python([instance for _, _, instance in python_calls])
            for state, entry, instance in python_calls:
                if run.loop_generation != generation:
                    return
                process = instance.process
                if instance.status != "running" or process is None:
                    continue  # stop()/fail_fast claimed it during the wait
                if process.proc.returncode is not None or self._now_fn() >= instance.deadline:
                    await self._apply_python_exit(run, state, entry, instance)
            # Re-check state before completion: stop() (or a policy transition)
            # can land while the collect above was in flight, and a run that
            # was stopped must never finalize as done.
            if not self._loop_alive(run, generation):
                return
            await self._evaluate_settles(run)
            if not self._loop_alive(run, generation):
                return
            if self._run_complete(run):
                await self._finalize(run)
                return
            if self._run_budget_exceeded(run):
                await self._pause_for_budget(run)
                return
            started = await self._spawn_ready(run, generation=generation, allow_backoff=True)
            if not self._loop_alive(run, generation):
                return
            if run.admission_backoff_until is not None and self._now_fn() < run.admission_backoff_until:
                # Admission is backed off: wait out the deadline in bounded
                # slices (capped at the collect poll timeout) instead of
                # hot-spinning -- and instead of blocking the lane with one
                # long sleep: children that settle during the slice are
                # collected on the next iteration, within the same bound a
                # normal collect wait already has.
                remaining = run.admission_backoff_until - self._now_fn()
                await self._sleep_fn(min(remaining, POLL_TIMEOUT_MS / 1000))
                continue
            if not run.pending_evaluations and self._resident_cap_starved(run):
                # Residents never settle, so a max_parallel cap held entirely
                # by resident instances never frees a slot: the queued work
                # would wait forever, and the no-in-flight stall check below
                # never fires because the residents keep children in flight.
                # End the run instead of polling a dead end; stop() still
                # tears the resident children down.
                reason = (
                    f"control loop stalled: resident instances hold every max_parallel {run.max_parallel} slot; "
                    "queued instances can never be admitted"
                )
                self._event(run, "executor_error", error=reason)
                run.state = "failed"
                try:
                    await self._milestone(run, "failed", reason)
                except Exception:
                    pass
                return
            resident_only_in_flight = all(
                state.lifecycle == "resident" for state, _, _ in in_flight
            )
            if (
                (not in_flight or resident_only_in_flight)
                and not started
                and not self._has_pending_instance(run)
                and not run.pending_evaluations
            ):
                # Defensive: nothing in flight, nothing admitted, nothing
                # pending -- or only resident instances in flight, which
                # never settle and can never unblock anything (residents
                # declare no outputs and no outgoing transitions, so a
                # pending entry's input source can only stay unsettled).
                # The one reachable shape is a pending entry whose input
                # source never settled; end the run instead of spinning.
                stuck = [
                    state_id
                    for state_id in run.order
                    for entry in run.states[state_id].entries
                    if entry.status == "pending" and not entry.instances
                ]
                if stuck:
                    reason = (
                        "control loop stalled: pending entry of state "
                        + ", ".join(repr(state_id) for state_id in stuck)
                        + " is waiting for an input source that never settled"
                    )
                else:
                    reason = "control loop stalled: no in-flight or pending work"
                self._event(run, "executor_error", error=reason)
                run.state = "failed"
                try:
                    await self._milestone(run, "failed", reason)
                except Exception:
                    pass
                return
            # Yield once per iteration. A real collect already waits up to
            # POLL_TIMEOUT_MS, but an instantly-settling host (tests, a fast
            # supervisor) must not hot-spin the loop and starve other tasks.
            await asyncio.sleep(0)

    # -- small helpers --------------------------------------------------------

    def _running_instance_count(self, run: FactoryRun) -> int:
        return sum(
            1
            for state in run.states.values()
            for entry in state.entries
            for instance in entry.instances
            if instance.status == "running"
        )

    def _resident_cap_starved(self, run: FactoryRun) -> bool:
        """True when queued instances can never be admitted: every
        ``max_parallel`` slot is held by a never-settling resident instance.

        Residents stay running until ``stop()`` tears them down, so a cap
        held entirely by resident instances never frees a slot and pending
        instances behind that cap would wait forever. One task instance in
        flight means a slot can still open on its settle, so that is not a
        dead end.
        """
        running = [
            state.lifecycle == "resident"
            for state in run.states.values()
            for entry in state.entries
            for instance in entry.instances
            if instance.status == "running"
        ]
        if len(running) < run.max_parallel or not self._has_pending_instance(run):
            return False
        return all(running)

    def _has_pending_instance(self, run: FactoryRun) -> bool:
        return any(
            instance.status == "pending"
            for state in run.states.values()
            for entry in state.entries
            for instance in entry.instances
        )

    def _pending_state_ids(self, run: FactoryRun) -> list[str]:
        return [state_id for state_id in run.order if run.states[state_id].status == "pending"]
