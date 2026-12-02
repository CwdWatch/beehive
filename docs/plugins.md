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

### Notes

- Project plugins of every project opened in the same worker or daemon process appear in that
  process's model list. Only the plugin directories of the session's own project run for it.
- The first routed turn starts the plugin host process (one per session); it restarts after a
  timeout or crash.
