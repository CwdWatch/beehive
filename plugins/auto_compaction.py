"""Automatic compaction trigger. Edit the constants; the defaults are Beehive's built-in behavior.

Beehive compacts at a turn boundary when the context is above the lower of ``THRESHOLD_PERCENT``
of the model's context window and ``THRESHOLD_TOKENS`` (None: no token limit). The threshold is
raised to keep the retained history and both summaries under it, and lowered so the request's
output budget still fits in the window. Without this plugin Beehive never compacts proactively
(``/compact`` and recovery after a context-overflow error still work). See docs/plugins.md.
"""

from beehive_plugin import AutoCompactionContext, Compact, on_auto_compaction

ENABLED = True
THRESHOLD_PERCENT = 95
THRESHOLD_TOKENS = None

# The smallest headroom kept under the window besides the output budget (the estimate error).
HEADROOM_FLOOR = 4_096


def threshold(
    context_window: int,
    max_output_tokens: int,
    reserve_tokens: int,
    keep_recent_tokens: int,
    percent: float = THRESHOLD_PERCENT,
    token_limit: int | None = THRESHOLD_TOKENS,
) -> int:
    """The context size above which to compact; 0 means never."""
    requested = int(context_window * (percent / 100))
    if token_limit is not None:
        requested = min(requested, token_limit)
    retention_floor = keep_recent_tokens + reserve_tokens * 2 + 1
    combined = max(0, context_window - max_output_tokens - max(reserve_tokens, HEADROOM_FLOOR))
    return min(max(requested, retention_floor), combined)


@on_auto_compaction
def compact(ctx: AutoCompactionContext) -> Compact | None:
    if not ENABLED or ctx.context_window <= 0:
        return None
    limit = threshold(ctx.context_window, ctx.max_output_tokens, ctx.reserve_tokens, ctx.keep_recent_tokens)
    return Compact() if limit > 0 and ctx.context_tokens > limit else None
