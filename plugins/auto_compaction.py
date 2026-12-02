"""Automatic compaction trigger. Edit the constants; the defaults are Beehive's built-in behavior.

Compaction runs at the lower of ``THRESHOLD_PERCENT`` of the model's context window and
``THRESHOLD_TOKENS`` (None: no token limit). See docs/plugins.md.
"""

from beehive_plugin import CompactionPolicy, PolicyContext, compaction_policy

ENABLED = True
THRESHOLD_PERCENT = 95
THRESHOLD_TOKENS = None


@compaction_policy
def policy(ctx: PolicyContext) -> CompactionPolicy:
    return CompactionPolicy(
        enabled=ENABLED,
        threshold_percent=THRESHOLD_PERCENT,
        threshold_tokens=THRESHOLD_TOKENS,
    )
