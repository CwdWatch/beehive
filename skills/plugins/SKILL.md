---
name: plugins
description: Write Beehive Python plugins for the user - router models that pick the serving model per turn (for example by plan usage left). Use when the user asks for a custom model name, custom routing, or custom context limits.
---

# Plugins

A plugin is one Python file in `~/.beehive/plugins/` (all sessions) or `<project>/.beehive/plugins/`
(one project). Edits apply on the next turn; no restart. Full reference: `docs/plugins.md`.

## Router model

```python
from beehive_plugin import router_model, RouteContext

@router_model(id="smart-opus", name="Smart Opus", context_window=400_000, max_tokens=64_000,
              reasoning=True, input=["text", "image"])
def route(ctx: RouteContext) -> str:          # "provider/model-id"
    week = ctx.usage("anthropic")              # PlanUsage or None
    if week and week.weekly_used_percent > 90:
        return "openai-codex/gpt-5.6-sol"
    return "anthropic/claude-opus-5-5"
```

The model shows as `plugin/smart-opus`. The user selects it like any model.

- `ctx.usage(provider)`: `anthropic` or `openai-codex`; fields `five_hour_used_percent`,
  `weekly_used_percent`, `five_hour_resets_at`, `weekly_resets_at` (any can be `None`).
- `ctx.available`: the `provider/model-id` strings you may return. Return one of them exactly.
- `ctx.turn.estimated_input_tokens`, `ctx.turn.has_images`, `ctx.session.is_subagent`, `ctx.session.cwd`.
- `route` must return within 5 s. An exception fails the turn with the plugin path and the
  traceback's last line: there is no fallback, so decide the fallback inside `route`.
- `context_window` and `max_tokens` are the limits Beehive reports and compacts against; requests
  use the smaller of these and the target's.

## Compaction policy and tool-result reminder

Replace the old settings `compaction.enabled/thresholdPercent/thresholdTokens/toolOutputReminderPercent`:

```python
from beehive_plugin import compaction_policy, tool_output_reminder, CompactionPolicy

@compaction_policy
def policy(ctx):                       # ctx.session, ctx.model (provider, id, context_window, max_tokens)
    return CompactionPolicy(enabled=True, threshold_percent=95, threshold_tokens=None)

@tool_output_reminder
def reminder(ctx):                     # percent of the window; None or 0 = off
    return 40
```

Provider refusals: `@provider_rejection def policy(ctx): return ProviderRejection(delivery="show" | "silence" | "route", target_session=None)`.
The release installs default plugins with constants at the top (`~/.beehive/plugins/auto_compaction.py`, `tool_output_reminder.py`, `provider_rejection.py`): edit those constants instead of writing a new hook.

Automatic compaction runs at the lower of `threshold_percent` of the window and `threshold_tokens`.
Without a plugin: enabled, 95%, no token limit, reminder 20%.

## Steps

1. Ask which models and which rule the user wants if they did not say. Check ids with `ctx.available`
   (write a first version that returns `ctx.available[0]` and read the model list in the picker).
2. Write the file with a short name, for example `~/.beehive/plugins/smart_opus.py`.
3. Tell the user to pick `plugin/<id>` in the model picker. A syntax error in the file shows in the model
   catalog errors.
