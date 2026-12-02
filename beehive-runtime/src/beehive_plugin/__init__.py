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
    "CompactionPolicy",
    "ModelInfo",
    "PlanUsage",
    "PolicyContext",
    "ProviderRejection",
    "RouteContext",
    "RouterModel",
    "SessionInfo",
    "TurnInfo",
    "compaction_policy",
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
class PolicyContext:
    session: SessionInfo
    #: The session's selected model (a router model reports its declared limits).
    model: ModelInfo


@dataclass(frozen=True)
class CompactionPolicy:
    """Automatic compaction: runs at the lower of ``threshold_percent`` of the model's context
    window and ``threshold_tokens`` (None: no token limit)."""

    enabled: bool = True
    threshold_percent: float = 95.0
    threshold_tokens: Optional[int] = None


_POLICIES: dict[str, Callable] = {}


def compaction_policy(
    policy: Callable[[PolicyContext], CompactionPolicy],
) -> Callable[[PolicyContext], CompactionPolicy]:
    """Decorate ``policy(ctx) -> CompactionPolicy``; the last one defined wins."""
    _POLICIES["compaction"] = policy
    return policy


def tool_output_reminder(
    reminder: Callable[[PolicyContext], Optional[int]],
) -> Callable[[PolicyContext], Optional[int]]:
    """Decorate ``reminder(ctx) -> percent | None``: the share of the context window (measured
    against the lower of the window and the compaction token limit) at which each request gets a
    tool-result reminder; None or 0 turns it off."""
    _POLICIES["tool_output_reminder"] = reminder
    return reminder


@dataclass(frozen=True)
class ProviderRejection:
    """What happens to a provider refusal or safety rejection notice.

    ``delivery``: ``"show"`` (blocked reply and recovery prompt in chat), ``"silence"`` (no row in
    chat) or ``"route"`` (a sanitized report goes to ``target_session``, a session id or name).
    """

    delivery: str = "show"
    target_session: Optional[str] = None


def provider_rejection(
    policy: Callable[[PolicyContext], ProviderRejection],
) -> Callable[[PolicyContext], ProviderRejection]:
    """Decorate ``policy(ctx) -> ProviderRejection``; the last one defined wins."""
    _POLICIES["provider_rejection"] = policy
    return policy
