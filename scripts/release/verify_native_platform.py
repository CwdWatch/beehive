#!/usr/bin/env python3
"""Reject a release verifier scheduled on the wrong OS or CPU architecture."""

import platform
import sys


def matches(alias, system, machine):
    runners = {
        "linux-x64": ("Linux", "x86_64"),
        "linux-arm64": ("Linux", "aarch64"),
        "darwin-x64": ("Darwin", "x86_64"),
        "darwin-arm64": ("Darwin", "arm64"),
    }
    return runners.get(alias) == (system, machine)


if __name__ == "__main__":
    alias = sys.argv[1]
    system, machine = platform.system(), platform.machine()
    if not matches(alias, system, machine):
        sys.exit(f"{alias}: unexpected runner platform {system} {machine}")
