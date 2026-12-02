"""The agent-facing ``rlm.factory`` reference, embedded so packaged kernels need no filesystem lookup."""

from __future__ import annotations


FACTORY_HELP: str = r"""# Factory

The factory runs state-machine workflows of spawned child agents. A stored
factory entry declares the machine — states, each backed by a subagent
spec, plus guarded transitions between them. `await rlm.factory.run('<spec_id>')`
spawns each state's subagent as an ordinary child, feeds captured outputs
into the successors' prompts, and drives the run to quiescence in a
background kernel task; the call returns immediately and the run continues
after the model turn ends. Use it when a workflow needs shape: fan-out,
bounded loops (review/fix until a verdict approves), joins, or one child
per list item.

The factory is opt-in: it ships disabled. Use `/settings` to view or
change the factory switch (the persisted setting is `factory.enabled` in the agent dir's
settings.json). While it is disabled, every `rlm.factory` call except
`help()` — run, status, stop, and resume — plus every factory harness
write (`create_factory` and updates of factory entries) refuses with one
clean error:
"the factory is disabled; enable it in /settings". `help()` answers
while disabled, so this guide stays readable before opting in.

## Store the spec

A factory spec is a continual-harness entry of kind `factory`.
`rlm.harness.create_factory(...)` validates at write time; an invalid spec
is never stored (generic `create`/`update` funnel through the same check).
The spec rides `machine=` (the native form) or `dag=` (sugar that compiles
to machine form) — pass exactly one. This review/fix loop is the shipped
pr-manager shape:

```python
rlm.harness.create_factory(
    "pr-manager",
    "Drive a PR through review/fix cycles, then keep a resident watcher on it.",
    id="pr-manager",
    machine={
        "run": {"budget_ms": 1_800_000, "max_parallel": 8, "max_transitions": 24},
        "states": [
            {
                "id": "entry", "entry": True,
                "subagent": {"prompt": (
                    "Identify the pull request for the current branch with "
                    "`gh pr view --json url`. Return a fenced json block of the form "
                    '{"pr_url": "https://github.com/owner/repo/pull/N"}. '
                    "Output only the json block.")},
                "outputs": [{"name": "pr_url", "type": "json"}],
            },
            {
                "id": "reviewing",
                "subagent": {"prompt": (
                    "Review the pull request at {pr_url} for merge-blocking "
                    "defects with `gh pr diff`. When a fix report is bound below, "
                    "verify the described fixes landed. Return a fenced json block "
                    'of the form {"verdict": {"approved": <true|false>, '
                    '"findings": ["at most three one-line findings"]}}. '
                    "Output only the json block.")},
                "inputs": [
                    {"name": "pr_url", "type": "json", "from": "entry.pr_url"},
                    {"name": "fix_report", "type": "json", "from": "fixing.fix_report", "optional": True},
                ],
                "outputs": [{"name": "verdict", "type": "json"}],
                "max_entries": 4,
            },
            {
                "id": "fixing",
                "subagent": {"prompt": (
                    "Address the review findings in the verdict below. First "
                    "reconcile any changes an earlier attempt left in the working "
                    "tree. Make the smallest targeted fixes, run the relevant "
                    "tests, and return a fenced json block of the form "
                    '{"fix_report": {"fixed": ["finding that was addressed"], '
                    '"skipped": ["finding left alone and why"]}}. '
                    "Output only the json block.\n\n{verdict}")},
                "inputs": [{"name": "verdict", "type": "json", "from": "reviewing.verdict"}],
                "outputs": [{"name": "fix_report", "type": "json"}],
                "max_entries": 3,
            },
            {
                "id": "monitoring",
                "subagent": {"prompt": "Stay resident as the watcher for {pr_url}: "
                    "report the `gh pr checks` state once, then remain available for "
                    "follow-up questions."},
                "inputs": [{"name": "pr_url", "type": "json", "from": "entry.pr_url"}],
                "lifecycle": "resident",
            },
        ],
        "transitions": [
            {"from": "entry", "to": "reviewing"},
            {"from": "reviewing", "to": "fixing",
             "when": {"output": "verdict", "path": "approved", "op": "eq", "value": False}},
            {"from": "reviewing", "to": "monitoring",
             "when": {"output": "verdict", "path": "approved", "op": "eq", "value": True}},
            {"from": "fixing", "to": "reviewing"},
        ],
    },
)
```

The example exercises the core forms: `entry` is an entry state; the two
guards select the next state from the reviewer's `verdict`; `fix_report` is
optional, so the reviewer's first entry binds a null sentinel before the
fixer ever runs and its re-entry re-binds the real report; `max_entries`
bounds the loop; `monitoring` is a `resident` that stays alive under the
parent session after the run ends. Both worked examples bound their
emitted payloads in the prompt — a capped findings list here, a capped
file list in the review-sweep example — because the executor's capture
cap still bounds very large payloads: an unbounded payload truncates at
the cap, fails to capture, and fails the producing state through its
`retries` and `failure_policy` instead of settling valueless.

## Authoring reference

- **States**: 1 to 1024, unique ids matching `^[a-z0-9][a-z0-9-]{0,63}$`; at
  least one state carries `"entry": true`. An entry state's inputs must all
  be optional: its first entry binds the null sentinel, and a later entry
  through a transition (a verify loop back into it) binds the real
  settle. A state runs either a `python` callable (see Python states) or
  a subagent. A state's `subagent` is a harness subagent entry id or title (its
  content is the prompt template; `metadata.model`/`metadata.thinking` are
  spawn settings) or an inline `{"prompt": ...}` object with optional
  `name`/`model`/`thinking`. The optional `name` labels the spawned
  children run-scoped (at most 64 characters, unique across the
  machine's states — a name another state's name can suffix onto, `foo`
  vs `foo-i1`, is rejected at write time): the spawn label is
  `<run6>-name` — the supervisor's sibling names are per-parent-session,
  and a parent session outlives its runs, so the run prefix keeps two
  runs of one machine from colliding; read the exact label from the
  `spawned` event's `name` or the status node's instance rows — and
  re-entries, foreach fan-out, and retries disambiguate with the same
  `-i<n>`/`-a<n>` suffixes the generated labels use; a suffixed label
  that would pass the host's 64-character cap shrinks its base with a
  digest of the full name, like the generated labels do.
- **Ports**: inputs and outputs of type `text` or `json`. An input binds
  `"from": "<state_id>.<output_name>"`; types must match, duplicates are
  rejected, and nothing can read from a resident. Bound values render into
  `{input_name}` placeholders (one pass; inputs without a placeholder are
  appended in a trailing `## Inputs` section). A required input whose source
  has not settled yet keeps the entry pending; over a settled source that
  offers no value (an errored settle, or a settle that captured nothing for
  the port) it fails the dependent entry, while
  `"optional": true` binds a null sentinel in every no-value case (a
  source that offers no value is not a value, so the dependent that
  declared the input optional proceeds). A state's own declared outputs
  capture from its settle's full answer: a declared port that binds no
  value — no parseable JSON for it (a fenced ```json block, or a bare
  JSON object ending the answer), or a payload past the executor's
  capture cap — is retried once and then FAILS the producing
  entry as a task failure (`retries`, then `failure_policy`, apply, and
  the answer stays preserved under `needs_verify`), so a valueless
  settle never reaches a dependent's bind. A required self-input is
  rejected at validation —
  `state X input 'name' cannot require itself: mark the self-input optional
  - a required one can never bind on the state's first entry` — while an
  optional self-input is the designed self-loop form (first entry binds
  null, re-entries bind the previous settle).
- **Transitions**: `{"from": ..., "to": ..., "on": "settled", "when": ...}`.
  Each settle is evaluated exactly once and every guard that passes fires
  (fan-out is legal); a fire onto a state at `max_entries` is recorded as a
  blocked transition. `from` may be a list of states: a join that fires
  once every source settled — once per source-settle combination — and may
  not carry a guard. Guards are `{"output": ..., "path": ..., "op": ...,
  "value": ...}` over the from-state's latest settle: `op` is one of `eq`,
  `ne`, `gt`, `gte`, `lt`, `lte`, `exists`, `contains`; `path` drills a
  dotted path into a `json` output; `eq`/`ne` compare JSON-strictly (a
  boolean never equals a number), comparison ops need a numeric value,
  `contains` a non-empty list, `exists` no value, and a missing or
  unparseable port fails every op except `exists`. Under `continue` a
  failed settle still fires guard-less transitions, so dependents run;
  their required input over the failed source then fails the dependent
  entry, while an optional input over the failed source binds the null
  sentinel and the dependent proceeds. Under the default `escalate` the
  failure never propagates that far (see bounds and policies).
- **Cycles are legal**: there is no acyclicity requirement — self-loops and
  back edges validate. The one rule is an entry state somewhere; a dag
  whose every node depends on another compiles to no entry states and is
  rejected.
- **foreach**: `{"over": "<input>", "max": 1..256}` expands one entry into
  one child per item of the named `json` input (clamped at `max`), each
  child rendered with its item bound as that input; an empty list settles
  the entry with no children.
- **Residents**: `"lifecycle": "resident"` states declare no outputs, no
  foreach, no retries, and no outgoing transitions, nothing reads from
  them, and their instance stays alive under the parent session after the
  run completes (stop the run to retire it).
- **Bounds and policies**: `run.max_parallel` (1..64, default 8) is the
  run's global budget of simultaneously running instances — not a
  per-node limit. `run.max_children` (default 10,000, capped at
  1,000,000) is the run's global budget of total admissions over its
  life — foreach expansions and retry re-spawns included (neither
  `max_parallel` nor `max_transitions` bounds children); reaching it
  pauses the run once, and `resume` continues past it as an explicit
  operator decision. `run.max_transitions` (default 10 per state, capped
  at 10,000) pauses the run once at the boundary, mid-settle; `resume`
  continues after the transitions that already fired without re-firing
  them. `run.budget_ms` pauses the run once when exceeded (in-flight
  children keep running). Per state: `max_entries` (default 1), `retries`
  (0..10, same rendered prompt), `budget_ms` (admission to settlement;
  exceeding it fails the attempt without a retry), and `failure_policy` —
  `fail_fast` (cancel every child, run failed), `continue` (entry stays
  errored; the run finishes and reports failed if any state errored; its
  failed settle fires guard-less transitions so dependents run), or
  `escalate` (the default: pause the run BEFORE the failed settle
  propagates — no transition fires and no downstream entry is spent — and
  `resume` re-admits the failed entry as a fresh attempt: same rendered
  prompt, same entry slot, fresh `retries`; a binding failure over a
  broken upstream re-binds and pauses again, so stop and fix the upstream
  or author the dependent's state with `continue`). A child whose worker
  died or whose supervisor link was lost is infra, not the task's
  failure: the executor re-checks it after a short quiet period, then
  re-spawns the same prompt once without spending `retries` or
  `max_entries`; a second death fails through `retries`/`failure_policy`
  like any task failure.
- **Retry re-renders the same prompt into a changed world**: a retry runs
  the same prompt after an earlier attempt already changed the external
  state it works on, so a prompt that mutates external state — a fixing
  state's worktree, a tracker, a remote API — states its recovery posture:
  reconcile (start from what the earlier attempt left with `git status`
  and `git diff`, keep the changes that already serve the task, revert
  half-finished edits) or reset to a clean baseline, never fail on the
  old state or duplicate finished work. Retries with no recovery note
  still validate: validation cannot judge prose.
- **Dead configurations fail loudly, never wedge**: a pending entry whose
  input source never settled, a `max_parallel` cap held entirely by
  never-settling residents with work queued, or nothing in flight and
  nothing pending each end the run as failed with the reason in the
  ledger. `wait` blocks on states are rejected at validation (not
  supported yet).

## Dag form

Sugar, not a second semantics: each node becomes a state entered once, a
node with no effective dependencies becomes an entry state, and the full
dependency set — `depends_on` plus every `inputs[].from` source — compiles
to ONE join transition, so a fan-in node waits for every parent. The
shipped review-sweep shape:

```python
rlm.harness.create_factory(
    "review-sweep",
    "Sweep the branch's changed files for findings, then merge them into one list.",
    id="review-sweep",
    dag={
        "run": {"budget_ms": 900_000, "max_parallel": 8},
        "nodes": [
            {
                "id": "files",
                "subagent": {"prompt": (
                    "List the files the current branch changes relative to the "
                    "base branch, capped at the eight most relevant. Return "
                    'a fenced json block of the form {"files": ["path/to/file", ...]}. '
                    "Output only the json block.")},
                "outputs": [{"name": "files", "type": "json"}],
            },
            {
                "id": "review",
                "subagent": {"prompt": (
                    "Review the changed file {files} for merge-blocking defects: "
                    "correctness bugs, regressions, unhandled error paths, missing "
                    "tests. Reply one short line: `<path>: <the most serious "
                    "problem, or 'clean'>`.")},
                "inputs": [{"name": "files", "type": "json", "from": "files.files"}],
                "outputs": [{"name": "found", "type": "text"}],
                "foreach": {"over": "files", "max": 8},
            },
            {
                "id": "report",
                "subagent": {"prompt": (
                    "Merge the review lines below into one fenced json block of "
                    'the form {"issues": [{"file": "path", "finding": "..."}]} '
                    "listing every file that is not clean. Output only the json "
                    "block.\n\n{found}")},
                "inputs": [{"name": "found", "type": "text", "from": "review.found"}],
            },
        ],
    },
)
```

## Python states

A state can run a Python function instead of spawning a child: it carries
`"python": {"import": "<module>", "callable": "<function>"}` in place of
`subagent` (exactly one of the two). Use it for deterministic routing and
data shaping — listing work items, filtering, reshaping one state's output
for the next — where a child agent would only spend budget.

- **Contract**: the executor calls `fn(inputs)` with a dict of the state's
  declared inputs bound to raw values (a `text` input as a string, a `json`
  input as the parsed value, an optional input with no value as `None`;
  entry states with no declared inputs get `{}`). The function returns a
  dict whose keys are exactly the declared output names (a `text` output must be a string);
  that dict is the settle's outputs, so guards and downstream inputs read
  it like any other state's. An `async def` function is awaited.
- **Isolation**: every call runs in a fresh, short-lived Python subprocess
  (the kernel's interpreter, isolated mode) in the session's working
  directory, which is on the import path, so a module next to your work
  imports. It has no `rlm`, no harness, no kernel globals, and cannot spawn
  agents. Prints go to stderr; only the returned dict goes to stdout.
- **Failures**: an exception (its stderr tail is the error), output that is
  not a dict, or keys that do not match the declared outputs fail the
  attempt: `retries` re-runs the call with the same inputs, then
  `failure_policy` applies. A bad import fails at run time the same way.
- **Time limit**: the state's `budget_ms`, else the run's `budget_ms`, else
  60 seconds. A call past its limit is killed and fails without a retry.
  `stop` and `fail_fast` kill running calls.
- **Pure functions**: calls are re-run on retry and on resume after an
  escalate pause, so a python state should depend only on its inputs.
  A running call belongs to its run and is lost with it on a kernel
  restart.
- Python states cannot be `resident` and cannot use `foreach`. A call holds
  a `max_parallel` slot but is no child: it does not count toward
  `max_children`.

A python state lists the work, then an agent state fans out over it:

```python
# my_tools.py in the session's working directory
def changed_files(inputs):
    import subprocess
    out = subprocess.run(["git", "diff", "--name-only", "main"],
                         capture_output=True, text=True, check=True).stdout
    return {"files": out.split()[:8]}
```

```python
rlm.harness.create_factory(
    "file-review",
    "Review each changed file.",
    id="file-review",
    machine={
        "states": [
            {"id": "files", "entry": True,
             "python": {"import": "my_tools", "callable": "changed_files"},
             "outputs": [{"name": "files", "type": "json"}]},
            {"id": "review",
             "subagent": {"prompt": "Review {file}; reply one line: `<path>: <problem or clean>`."},
             "inputs": [{"name": "file", "type": "json", "from": "files.files"}],
             "foreach": {"over": "file", "max": 8}},
        ],
        "transitions": [{"from": "files", "to": "review"}],
    },
)
```

## Run and steer

```python
result = await rlm.factory.run("pr-manager")
# {"run_id": "...", "spec_id": "pr-manager", "nodes": 4, "max_parallel": 8,
#  "started": ["entry"], "pending": []}  — returns immediately.

status = await rlm.factory.status(result["run_id"])
status["state"]    # running | stopping | paused | done | failed | stopped
status["nodes"]    # per state: status, entries_used/max_entries, instances,
                   # latest answer_preview, error
status["events"]   # trailing ledger: spawned, settled, answer_captured,
                   # transition_fired, node_error, milestone, ...
status["usage"]    # spawns, settled, tool_uses, max_parallel, max_children, running,
                    # transitions_fired
status["needs_verify"]  # (when set) states whose entry keeps a
                        # provisional answer: a child exit with text, or a
                        # settled answer whose declared output failed to
                        # capture (worker deaths are liveness-checked and
                        # re-spawned by the executor first) - the entry row
                        # carries the provisional_answer preview
status["pause_reason"]  # (paused) why the run paused; with "last_error" (the
status["last_error"]    # last admission/bind failure) and a one-line "remedy"
```

`graph()` and `watch()` are the live monitoring views this namespace
ships alongside the stacked live-view PR's TUI page:

```python
graph = await rlm.factory.graph(result["run_id"])
# {"run_id": "...", "spec_id": "pr-manager", "state": "running",
#  "machine": {"order": [...], "states": [...],
#              "transitions": [...], "run": {...}},
#  "nodes": [...], "active_nodes": [...], "last_fired": [...],
#  "events": [...], "usage": {...}, "budget": {"limit_ms": ...,
#  "consumed_ms": ...}}  — structure fused with live state.

every = await rlm.factory.graph()        # every live run ({"runs": [...]})
spec = await rlm.factory.graph("pr-manager")  # a stored spec's static graph

watched = await rlm.factory.watch(result["run_id"], 30)
# the same fused snapshot plus "changed" — the call blocks until the
# run's state/instance shape changes or the bounded timeout elapses,
# so one call streams a run's progress without polling `status()`.
```

- `graph(ref)` fuses the machine's structure (states, guarded
  transitions, the declared order) with the live run's overlay (the
  node reports, active nodes, recently fired edges, the event tail,
  usage, budget consumed); a stored spec id answers the static
  structure, and no ref answers every live run.
- `watch(run_id, timeout)` returns immediately with the snapshot when
  nothing changed, blocks until the run's state/instance shape changes,
  and answers `"changed": false` on the bounded timeout.

- `run` re-validates the spec and resolves every subagent reference first,
  reporting all failures in one `ValueError` and starting nothing on any
  failure; `name=` labels the run in status and the TUI.
- Pause and failure notices (escalate, budget, max_transitions,
  max_children, failed, finished) arrive as quiet notices in the
  conversation once per kind per run (an escalate pause notifies again
  after each resume), the pause notices with the resume call spelled
  out — a paused run does not need polling to be noticed.
- `stop(run_id)` cancels every running child of the run (idempotent);
  `resume(run_id)` continues a paused run and raises on a non-paused one;
  after an escalate pause it first re-admits the failed entry.
- The activity lane the daemon and TUI speak is camelCase on the wire
  (`runId`, `specId`, `timeoutMs`); the kernel API here
  (`rlm.factory.*`) is snake_case.

## Discovering machines

- The machine library: machines are `MACHINE.md` files (frontmatter plus
  one fenced `machine-spec` block), one directory per machine, resolved
  from two levels — the bundled seeds shipped inside the runtime (visible
  in every install; `BEEHIVE_MACHINES_DIR` redirects the level at a
  team directory) first, the personal `machines/` library under the agent
  dir second; the earlier level wins on name conflicts. `beehive
  factory list | import | export` manages them: list shows only what
  parses and validates (broken files print as warnings), import runs the same
  write-time validation as a stored spec so an invalid machine never
  persists, and export copies a library machine verbatim to a fresh path
  (an existing target is refused, never overwritten). `rlm.factory.run('<name>')`
  runs a library machine directly without creating a harness entry; a
  machine that exists but is broken names its errors
  instead of pretending the name is unknown. The bundled seeds are
  `builder`, `pr-manager`, and `review-sweep`; the worked examples above
  derive from their shapes.
- The TUI factory page: the activity dock's `⚙ N factory` group (Enter or
  click) opens one live diagram per run, newest run first. The up/down
  arrows walk the run headers and the states that spawned a child;
  Enter or Right opens the selected state's latest child session, and
  Left or Esc closes the page. Ctrl+X (the agents view's stop key) twice
  stops the selected row: the whole run on its header, or the state's
  running child (that attempt fails under the state's `retries` and
  `failure_policy`). `r` resumes a paused run.

## Safety

- Every subagent state spawns real children that spend budget. Bound loops with
  `max_entries`, `max_transitions`, and `run.max_children` (total
  admissions); the default `escalate` policy pauses
  instead of failing, so read `status` (or the notice) before resuming.
- Outputs bind from the child's full final answer (the collect envelope
  carries it; the executor caps its own capture at 65,536 characters,
  the same bound the daemon puts on the envelope's answer text): a
  fenced json output block binds whole as long as it fits that cap (a
  bare JSON object that ends the answer binds too), so keep declared
  outputs compact — the rosters and ledger previews stay ~160 characters
  — and let the full answer live in the child's session.
- Run registries live in kernel memory: a kernel restart loses `status`
  for old runs, but the children keep running under the supervisor
  (`rlm.list_subagents` sees them). Stop runs before restarting, or
  delete the children by hand afterwards.
- Residents outlive their run; stop the run (or tear down the session) to
  retire them. Prefer `rlm.factory.stop(run_id)` over deleting a factory
  child by hand — the executor claims and cancels children itself, and a
  hand deletion surfaces as a child failure through the state's policy.
"""
