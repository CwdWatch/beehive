"""Tool-result reminder. Edit the constant; the default is Beehive's built-in behavior.

Every model request carries a reminder to release unused tool results while they occupy at least
``PERCENT`` of the model's context window (measured against the lower of the window and the
compaction token limit). None or 0 turns the reminder off. See docs/plugins.md.
"""

from beehive_plugin import PolicyContext, tool_output_reminder

PERCENT = 20


@tool_output_reminder
def reminder(ctx: PolicyContext) -> int | None:
    return PERCENT
