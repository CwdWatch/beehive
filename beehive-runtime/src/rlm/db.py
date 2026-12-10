"""Connection to Beehive's SQLite database (``<agent dir>/beehive.db``).

The daemon creates the schema; the runtime only reads and writes rows.
Writes use ``with write() as conn:`` so each update is one BEGIN IMMEDIATE
transaction, the same locking the Go side uses.
"""

from __future__ import annotations

import contextlib
import sqlite3
from collections.abc import Iterator

from .paths import agent_dir

FILE_NAME = "beehive.db"


def path() -> str:
    return str(agent_dir() / FILE_NAME)


def connect() -> sqlite3.Connection:
    conn = sqlite3.connect(path(), timeout=30, isolation_level=None)
    conn.execute("PRAGMA journal_mode=WAL")
    conn.execute("PRAGMA synchronous=FULL")
    conn.execute("PRAGMA foreign_keys=ON")
    conn.execute("PRAGMA busy_timeout=30000")
    return conn


@contextlib.contextmanager
def write() -> Iterator[sqlite3.Connection]:
    conn = connect()
    try:
        conn.execute("BEGIN IMMEDIATE")
        try:
            yield conn
        except BaseException:
            conn.execute("ROLLBACK")
            raise
        conn.execute("COMMIT")
    finally:
        conn.close()
