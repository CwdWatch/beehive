"""Beehive plugin API: write a router model in a plain Python file.

Drop a module in ``~/.beehive/plugins/`` or ``<project>/.beehive/plugins/``::

    from beehive_plugin import router_model, RouteContext

    @router_model(id="smart-opus", name="Smart Opus", context_window=400_000)
    def route(ctx: RouteContext) -> str:
        week = ctx.usage("anthropic")
        if week and week.weekly_used_percent > 90:
            return "openai-codex/gpt-5.6-sol"
        return "anthropic/claude-opus-5-5"

The model shows up as ``plugin/smart-opus``. The route function runs once per
dispatched turn and returns the ``provider/model-id`` that serves that turn.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Callable, Optional, Sequence

__all__ = [
    "AutoCompactionContext",
    "Compact",
    "ModelInfo",
    "PlanUsage",
    "ProviderRejectionActions",
    "ProviderRejectionContext",
    "RequestContext",
    "RouteContext",
    "RouterModel",
    "SessionInfo",
    "TurnInfo",
    "compaction_policy",
    "on_auto_compaction",
    "on_model_request",
    "on_provider_rejection",
    "provider_rejection",
    "router_model",
    "tool_output_reminder",
]


@dataclass(frozen=True)
class PlanUsage:
    """Subscription plan usage; percentages are 0-100, resets are ISO-8601 or None."""

    five_hour_used_percent: Optional[float]
    weekly_used_percent: Optional[float]
    five_hour_resets_at: Optional[str]
    weekly_resets_at: Optional[str]


@dataclass(frozen=True)
class SessionInfo:
    active_id: str
    session_id: str
    cwd: str
    name: Optional[str]
    depth: int
    is_subagent: bool


@dataclass(frozen=True)
class TurnInfo:
    estimated_input_tokens: int
    has_images: bool


@dataclass
class RouteContext:
    session: SessionInfo
    turn: TurnInfo
    #: Selectable models as ``provider/model-id`` (router models excluded).
    available: Sequence[str]
    _usage: Callable[[str], Optional[PlanUsage]] = field(repr=False, default=lambda provider: None)

    def usage(self, provider: str) -> Optional[PlanUsage]:
        """Plan usage for ``anthropic`` or ``openai-codex``; None when unavailable."""
        return self._usage(provider)


@dataclass(frozen=True)
class RouterModel:
    id: str
    name: str
    context_window: int
    max_tokens: int
    reasoning: bool
    input: Sequence[str]
    route: Callable[[RouteContext], str]


_REGISTRY: list[RouterModel] = []


def router_model(
    *,
    id: str,
    name: Optional[str] = None,
    context_window: int = 200_000,
    max_tokens: int = 32_000,
    reasoning: bool = True,
    input: Sequence[str] = ("text", "image"),
) -> Callable[[Callable[[RouteContext], str]], Callable[[RouteContext], str]]:
    """Register ``route(ctx) -> "provider/model-id"`` as the selectable model ``plugin/<id>``."""

    def register(route: Callable[[RouteContext], str]) -> Callable[[RouteContext], str]:
        _REGISTRY.append(
            RouterModel(id, name or id, context_window, max_tokens, reasoning, tuple(input), route)
        )
        return route

    return register


@dataclass(frozen=True)
class ModelInfo:
    provider: str
    id: str
    context_window: int
    max_tokens: int


@dataclass(frozen=True)
class RequestContext:
    """What a model-request hook sees, before every request to the model."""

    session: SessionInfo
    model: ModelInfo
    #: Estimated tokens of the context this request sends.
    context_tokens: int
    #: Estimated tokens of tool results that are still live (not released).
    tool_output_tokens: int


#: Hooks registered by the plugin file being loaded, by hook name, in definition order.
_HOOKS: dict[str, list[Callable]] = {}


def on_model_request(
    hook: Callable[[RequestContext], Optional[str]],
) -> Callable[[RequestContext], Optional[str]]:
    """Decorate ``hook(ctx) -> str | None``: the returned text is appended to the request's tail
    context (not saved to the transcript). Runs on every model request, so keep it fast;
    a hook that raises or takes over 2 seconds adds nothing. Several hooks may exist: their
    texts are joined in plugin-file order."""
    _HOOKS.setdefault("model_request", []).append(hook)
    return hook


@dataclass(frozen=True)
class AutoCompactionContext:
    """What an auto-compaction hook sees at each turn boundary and before each prompt."""

    session: SessionInfo
    model: ModelInfo
    #: Estimated tokens of the live context.
    context_tokens: int
    context_window: int
    #: Output budget (tokens) of the session's next model request.
    max_output_tokens: int
    #: The session's compaction settings: headroom for the summarizer, and recent tokens kept.
    reserve_tokens: int
    keep_recent_tokens: int


@dataclass(frozen=True)
class Compact:
    """Returned by an auto-compaction hook: compact the session's context now."""


def on_auto_compaction(
    hook: Callable[[AutoCompactionContext], Optional[Compact]],
) -> Callable[[AutoCompactionContext], Optional[Compact]]:
    """Decorate ``hook(ctx) -> Compact | None``: the proactive compaction trigger. Without such a
    hook Beehive never compacts proactively (manual ``/compact`` and recovery after a
    context-overflow error still work). A hook that raises or takes over 2 seconds compacts
    nothing."""
    _HOOKS.setdefault("auto_compaction", []).append(hook)
    return hook


@dataclass(frozen=True)
class ProviderRejectionContext:
    """What a provider-rejection hook sees when a provider refused or blocked a reply."""

    session: SessionInfo
    model: ModelInfo
    #: ``"refusal"`` or ``"safety"``.
    kind: str


@dataclass(frozen=True)
class ProviderRejectionActions:
    """What to do about a rejection; every field is optional.

    ``hide_reply``: do not show the blocked reply in clients.
    ``prompt``: queue this prompt to the session (the agent still continues from the same
    context); ``hide_prompt`` keeps that prompt out of clients.
    ``report_to``: send a sanitized report (the rejection kind only) to this session id or name.
    """

    hide_reply: bool = False
    prompt: Optional[str] = None
    hide_prompt: bool = False
    report_to: Optional[str] = None


def on_provider_rejection(
    hook: Callable[[ProviderRejectionContext], Optional[ProviderRejectionActions]],
) -> Callable[[ProviderRejectionContext], Optional[ProviderRejectionActions]]:
    """Decorate ``hook(ctx) -> ProviderRejectionActions | None``. Runs once per agent run, on its
    first rejected reply. Without such a hook the blocked reply shows in chat and nothing else
    happens."""
    _HOOKS.setdefault("provider_rejection", []).append(hook)
    return hook


def _removed(name: str, replacement: str) -> Callable:
    def decorator(function: Callable) -> Callable:
        raise RuntimeError(
            f"{function.__code__.co_filename}: @{name} was removed; {replacement}"
        )

    decorator.__name__ = name
    return decorator


tool_output_reminder = _removed(
    "tool_output_reminder",
    "write an @on_model_request hook that returns the reminder text "
    "(see plugins/tool_output_reminder.py in the Beehive release)",
)
compaction_policy = _removed(
    "compaction_policy",
    "write an @on_auto_compaction hook that returns Compact() "
    "(see plugins/auto_compaction.py in the Beehive release)",
)
provider_rejection = _removed(
    "provider_rejection",
    "write an @on_provider_rejection hook that returns the actions to take "
    "(see plugins/provider_rejection.py in the Beehive release)",
)
