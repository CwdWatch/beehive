# Plugins

A plugin is a plain Python file that changes harness behavior. Beehive loads `*.py` files from:

- `~/.beehive/plugins/` (every session)
- `<project>/.beehive/plugins/` (sessions in that project)

Plugins run with the kernel venv's Python, which ships the `beehive_plugin` package. A file
change is picked up on the next call; no restart is needed. If a plugin fails to import, its
error is shown with the model catalog errors.

## Router models

A router model is a model with your own name and your own routing rule. It appears in the model
picker as `plugin/<id>`. You can select it, make it the default model, or pass it to
`rlm.spawn(model=...)`. `allowedModels` applies to it: allow it with `plugin/*`.

```python
from beehive_plugin import router_model, RouteContext

@router_model(id="smart-opus", name="Smart Opus", context_window=400_000, max_tokens=64_000,
              reasoning=True, input=["text", "image"])
def route(ctx: RouteContext) -> str:          # returns "provider/model-id"
    week = ctx.usage("anthropic")              # plan usage or None
    if week and week.weekly_used_percent > 90:
        return "openai-codex/gpt-5.6-sol"
    return "anthropic/claude-opus-5-5"
```

`route` runs once per dispatched turn. Every model call of that turn, including its compaction,
uses the model it returns. The assistant messages record the real provider and model, and the
web status bar shows `Smart Opus → claude-opus-5-5`.

### RouteContext

| Field | Meaning |
| --- | --- |
| `ctx.session` | `active_id`, `session_id`, `cwd`, `name`, `depth`, `is_subagent` |
| `ctx.turn` | `estimated_input_tokens`, `has_images` |
| `ctx.available` | Selectable `provider/model-id` strings (router models excluded; `allowedModels` applied) |
| `ctx.usage(provider)` | `PlanUsage` or `None` |

`PlanUsage` has `five_hour_used_percent`, `weekly_used_percent`, `five_hour_resets_at`,
`weekly_resets_at`. Percentages are 0-100; any field can be `None`. Supported providers:

- `anthropic`: Claude OAuth login (the `/usage` numbers of Claude Code).
- `openai-codex`: ChatGPT/Codex login (the primary and secondary windows of Codex CLI).

Other providers, and providers without a stored OAuth login, return `None`. Results are cached
for 60 seconds per provider.

### Limits

- The router's `context_window` and `max_tokens` are what Beehive reports for the session
  (context %, compaction threshold). Requests to the target use the smaller of the router's and
  the target's limits.
- `route` must answer within 5 seconds.
- If `route` raises, times out, or returns a model that is not in `ctx.available`, the turn
  fails with an error that names the plugin file and the last line of the traceback. There is
  no fallback; handle the cases you care about inside `route`.
- Output printed by a plugin goes to the worker's stderr, not to the conversation.

## Default plugins

The release ships `plugins/auto_compaction.py`, `plugins/tool_output_reminder.py` and
`plugins/provider_rejection.py`, with Beehive's defaults as constants at the top of each file.
`install-rust.sh` copies them (and `workflows/`) into `~/.beehive/plugins` and `~/.beehive/workflows`.
Each one implements its whole feature with the hooks below; the constants at the top are the settings.
Delete a file to switch its feature off: auto-compaction, the reminder and the rejection recovery
prompt then do not happen. `tool_output_reminder.py` sets `PERCENT` (default 20) and `TOKEN_LIMIT`
(default `None`; set it to the token limit of your compaction plugin so the reminder fires before a
token-capped compaction). `auto_compaction.py` has `ENABLED`, `THRESHOLD_PERCENT` (95) and
`THRESHOLD_TOKENS` (`None`). `provider_rejection.py` has `DELIVERY` and `TARGET_SESSION`.
Edit the constants there. A later install updates a file only while you have not edited it; an edited
file is never touched. The installer also refreshes the kernel venv, so `beehive_plugin` is importable
right after an upgrade; if that step fails it happens when the first session starts a kernel.

## Hooks

Hooks let a plugin own a feature that runs inside a session. A hook file declares handlers with a
decorator. Several plugin files may declare the same hook; they run in plugin-file order.
The session keeps one plugin host process; every hook call goes to it, so the cost is one
JSON line each way, not a Python start. A hook call must answer within 2 seconds. A handler that raises,
returns the wrong type, or times out does nothing for that call; the error is printed once per hook on
the worker's stderr. A hook never fails a turn. Without a plugin for a hook, Beehive does nothing for it.

All contexts have `ctx.session` (`SessionInfo`, as in `RouteContext`) and `ctx.model` (`ModelInfo`:
`provider`, `id`, `context_window`, `max_tokens` of the model the call is about).

### `@on_model_request`: text for the request tail

```python
from beehive_plugin import on_model_request, RequestContext

@on_model_request
def note(ctx: RequestContext) -> str | None:   # appended to the request's tail context
    ...
```

Runs before every model request. The returned text is added to the request's tail context after
Beehive's own tail text. It is not saved to the transcript. `ctx.context_tokens` is an estimate of the
tokens the request sends. `ctx.tool_output_tokens` is the estimate of live (not released) tool results.
Keep the handler cheap.

### `@on_auto_compaction`: the proactive compaction trigger

```python
from beehive_plugin import on_auto_compaction, AutoCompactionContext, Compact

@on_auto_compaction
def compact(ctx: AutoCompactionContext) -> Compact | None:
    return Compact() if ctx.context_tokens > 100_000 else None
```

Runs at each turn boundary and before each prompt. Returning `Compact()` compacts the session's
context now. Facts: `context_tokens` (live context, usage from before the newest compaction does not
count), `context_window`, `max_output_tokens` (the next request's output budget), `reserve_tokens`
and `keep_recent_tokens` (the compaction settings, which stay settings). Without such a hook there is no
proactive compaction. Manual `/compact`, the remote/summary machinery and the recovery after a
context-overflow error are in Beehive and still work. The per-session auto-compaction toggle gates
this hook and does not persist.

### `@on_provider_rejection`: refused or blocked replies

```python
from beehive_plugin import on_provider_rejection, ProviderRejectionContext, ProviderRejectionActions

@on_provider_rejection
def rejected(ctx: ProviderRejectionContext) -> ProviderRejectionActions | None:
    return ProviderRejectionActions(prompt="Try another approach.", hide_prompt=True, report_to="<session id>")
```

Runs on the first rejected reply of an agent run. `ctx.kind` is `"refusal"` or `"safety"`. Actions
(all optional): `hide_reply` (keep the blocked reply out of clients), `prompt` (queue this prompt to
the session), `hide_prompt` (keep that prompt out of clients), `report_to` (a session id or name that
gets a sanitized report with the kind only). The agent's own context is the same whatever is hidden.
Without a hook the blocked reply shows in chat and nothing else happens.

### Removed decorators

`@tool_output_reminder`, `@compaction_policy` and `@provider_rejection` no longer exist. A plugin file
that uses one fails to load, with an error that names the file and the replacement. Port your edited
copy of the default plugin (or copy the new default and re-apply your constants).

### Notes

- Project plugins of every project opened in the same worker or daemon process appear in that
  process's model list. Only the plugin directories of the session's own project run for it.
- The first routed turn or hook call starts the plugin host process (one per session); it restarts after a
  timeout or crash. `BEEHIVE_PLUGIN_PYTHON` overrides the interpreter that runs plugins.
