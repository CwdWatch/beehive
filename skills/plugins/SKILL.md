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

## Hooks

Hooks let a plugin own a feature. Each is a decorator on a function of one context; the context has
`ctx.session` and `ctx.model` (provider, id, context_window, max_tokens). A hook must answer in 2 s,
and a hook that fails does nothing (logged once). Without a plugin the feature does not happen.

```python
from beehive_plugin import (on_model_request, on_auto_compaction, on_provider_rejection,
                            Compact, ProviderRejectionActions)

@on_model_request              # ctx.context_tokens, ctx.tool_output_tokens -> text for the request tail, or None
def note(ctx): ...

@on_auto_compaction            # ctx.context_tokens, context_window, max_output_tokens, reserve_tokens, keep_recent_tokens
def compact(ctx):              # -> Compact() to compact now, or None
    return Compact() if ctx.context_tokens > 100_000 else None

@on_provider_rejection         # ctx.kind: "refusal" | "safety"
def rejected(ctx):             # -> ProviderRejectionActions(hide_reply, prompt, hide_prompt, report_to) or None
    return ProviderRejectionActions(prompt="Try another approach.")
```

The release installs default plugins with constants at the top (`~/.beehive/plugins/auto_compaction.py`,
`tool_output_reminder.py`, `provider_rejection.py`): edit those constants instead of writing a new hook.
Deleting a default plugin switches its feature off. The old decorators `@compaction_policy`,
`@tool_output_reminder` and `@provider_rejection` are removed; a file that uses one fails to load with a
message that names the file and the replacement.

## Steps

1. Ask which models and which rule the user wants if they did not say. Check ids with `ctx.available`
   (write a first version that returns `ctx.available[0]` and read the model list in the picker).
2. Write the file with a short name, for example `~/.beehive/plugins/smart_opus.py`.
3. Tell the user to pick `plugin/<id>` in the model picker. A syntax error in the file shows in the model
   catalog errors.
