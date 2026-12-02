"""Environment-derived locations shared by the runtime modules."""

from __future__ import annotations

import os
from pathlib import Path


def env_dir(name: str) -> str | None:
    """The env value, with set-but-empty treated as unset.

    A bare ``""`` would skip fallbacks such as the session-dir default and land
    local writes in the global agent-dir.
    """
    value = (os.environ.get(name) or "").strip()
    return value or None


def agent_dir() -> Path:
    """The Beehive config dir. ``resolve()`` keeps a relative override from
    depending on the kernel's cwd."""
    return Path(env_dir("BEEHIVE_CODING_AGENT_DIR") or Path.home() / ".beehive").expanduser().resolve()
