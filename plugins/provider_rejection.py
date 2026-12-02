"""Provider refusal and safety-rejection notices. Edit the constants; the default is Beehive's
built-in behavior.

``DELIVERY``: "show" (blocked reply and recovery prompt in chat), "silence" (no row in chat) or
"route" (a sanitized report goes to ``TARGET_SESSION``, the id of an existing session).
See docs/plugins.md.
"""

from beehive_plugin import PolicyContext, ProviderRejection, provider_rejection

DELIVERY = "show"
TARGET_SESSION = None


@provider_rejection
def policy(ctx: PolicyContext) -> ProviderRejection:
    return ProviderRejection(delivery=DELIVERY, target_session=TARGET_SESSION)
