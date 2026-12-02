---
name: factory
description: "Run state-machine workflows of spawned child agents: store a validated machine or dag spec as a continual-harness factory entry (rlm.harness.create_factory), then run, watch, stop, and resume it through rlm.factory. For the full authoring reference and API guide, call rlm.factory.help() in the kernel."
---

# Factory

The factory runs state-machine workflows of spawned child agents. A stored
factory entry — harness kind `factory`, written with
`rlm.harness.create_factory` — declares the machine: states, each backed by
a subagent spec, plus guarded transitions between them. The spec validates
at write time (machine form, or `dag` sugar that compiles to one; pass
exactly one), and an invalid spec is never stored.
`await rlm.factory.run('<spec_id>')` then spawns each state's subagent as an
ordinary child, feeds captured outputs into the successors' prompts, and
drives the run to quiescence in a background kernel task — the call
returns immediately and the run continues after the model turn ends. Use
it when a workflow needs shape: fan-out, bounded loops (review/fix until a
verdict approves), joins, or one child per list item.

**For the full authoring reference and API guide — states, ports, guards,
joins, foreach, residents, budgets and policies, and the `rlm.factory`
run/status/stop/resume/graph/watch calls with worked examples — call
`rlm.factory.help()` in the kernel.**

## The opt-in gate

The factory ships disabled. `rlm.factory.help()` answers while it is off
(the authoring guide stays readable before opting in), but every other
`rlm.factory` call and every factory harness write refuses with one
message: `the factory is disabled; enable it in /settings`. The user can
view or change the factory switch in `/settings`. Disabling it is refused
while the session still has live runs, or while a client with the factory
lane cannot verify the count. The switch persists `factory.enabled` in
the agent directory's settings.json. Restart the client after enabling
it to see the factory dock group and page.

## Discovering machines

- The machine library: machines are `MACHINE.md` files, one directory
  per machine — the bundled seeds ship inside the runtime package (wheel
  package data, `rlm/machines/<name>/MACHINE.md`; `BEEHIVE_MACHINES_DIR`
  redirects that level at a team directory), and the personal library
  lives under the agent dir. `beehive factory list | import | export`
  manages them. The seeds are `builder`, `pr-manager`, and `review-sweep`.
- The TUI factory page: the activity dock's `⚙ N factory` group (Enter or
  click) opens one live diagram per run, newest run first. The up/down
  arrows walk the run headers and the states that spawned a child;
  Enter or Right opens the selected state's latest child session, and
  Left or Esc closes the page. Ctrl+X (the agents view's stop key) twice
  stops the selected row: the whole run on its header, or the state's
  running child (that attempt fails under the state's `retries` and
  `failure_policy`). `r` resumes a paused run.
