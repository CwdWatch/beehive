"""Beehive refine skill: continual harness refinement from the kernel.

Refinement runs host-side (the same implementation as /refine); these
functions are thin typed wrappers over the generic host bridge
(`rlm.host_request`). They only work inside the Beehive Python kernel.
"""

from __future__ import annotations

from typing import Any

from rlm import host_request


async def status() -> dict[str, Any]:
    """Read current refine state.

    Returns a dict with `pending` (whether a requested refine is already
    queued for this turn) and `in_flight` (whether a refine is currently
    planning or applying).
    """
    return await host_request("refine.status")


async def run(
    instructions: str | None = None,
    global_: bool = False,
    group_: bool = False,
) -> dict[str, Any]:
    """Schedule continual harness refinement.

    Refinement never runs mid-cell: it runs when the current turn ends and
    the harness applies changes and rebuilds the system prompt, then resumes
    you automatically. Returns `{"scheduled": True}`, or
    `{"scheduled": False, "reason": ...}` when refinement cannot start.
    Optional `instructions` focus the refinement on a specific observation.
    Set `global_=True` to target the global (cross-session) harness store, or
    `group_=True` to target the store shared by every session in this session's
    group (an error when the session has no group); omit both for local
    (session-scoped) refinement. The two flags are mutually exclusive.
    """
    if instructions is not None and not isinstance(instructions, str):
        raise TypeError(
            f"instructions must be str or None, got {type(instructions).__name__}"
        )
    if not isinstance(global_, bool):
        raise TypeError(f"global_ must be bool, got {type(global_).__name__}")
    if not isinstance(group_, bool):
        raise TypeError(f"group_ must be bool, got {type(group_).__name__}")
    if global_ and group_:
        raise ValueError("global_ and group_ are exclusive: a refinement targets one scope")
    payload: dict[str, Any] = {}
    if instructions is not None:
        payload["instructions"] = instructions
    if global_:
        payload["global"] = True
    if group_:
        payload["group"] = True
    return await host_request("refine.run", payload)
