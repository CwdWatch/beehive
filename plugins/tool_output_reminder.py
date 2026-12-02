"""Tool-result reminder. Edit the constants.

Every model request carries a reminder to release unused tool results while they occupy at least
``PERCENT`` of the context window. The window is the lower of the model's window and
``TOKEN_LIMIT`` (set it to the token limit of your auto-compaction plugin so the reminder still
fires first). ``PERCENT`` of None or 0 turns the reminder off. See docs/plugins.md.
"""

from beehive_plugin import RequestContext, on_model_request

PERCENT = 20
TOKEN_LIMIT = None

NOTICE = (
    "[tool-output-pressure] Tool results are taking up a significant part of the context window. "
    "Use rlm.release() for results you no longer need."
)


def window_tokens(context_window: int, token_limit: int | None) -> int:
    return min(context_window, token_limit) if token_limit else context_window


def at_or_above(tool_output_tokens: int, window: int, percent: int | None) -> bool:
    return bool(window and percent) and tool_output_tokens * 100 >= window * percent


@on_model_request
def remind(ctx: RequestContext) -> str | None:
    window = window_tokens(ctx.model.context_window, TOKEN_LIMIT)
    return NOTICE if at_or_above(ctx.tool_output_tokens, window, PERCENT) else None
