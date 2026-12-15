"""Create the harness schema used by isolated runtime fixtures."""

import re
import sqlite3
from pathlib import Path


def init_db(home: Path, *migrations: str) -> None:
    home.mkdir(parents=True, exist_ok=True)
    with sqlite3.connect(home / "beehive.db") as conn:
        if "internal/daemon/persistent_shells_db.go" in migrations:
            migrations = ("internal/core/mailbox_db.go", *migrations)
        for migration in migrations:
            source = (Path(__file__).resolve().parents[2] / migration).read_text()
            for sql in re.findall(r"SQL: `([\s\S]*?)`", source):
                conn.executescript(sql)


def init_harness_db(home: Path) -> None:
    init_db(home, "internal/core/harness_db.go")
