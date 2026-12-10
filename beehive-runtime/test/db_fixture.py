"""Create the harness schema used by isolated runtime fixtures."""

import re
import sqlite3
from pathlib import Path


def init_db(home: Path, *migrations: str) -> None:
    home.mkdir(parents=True, exist_ok=True)
    with sqlite3.connect(home / "beehive.db") as conn:
        for migration in migrations:
            source = (Path(__file__).resolve().parents[2] / migration).read_text()
            sql = re.search(r"SQL: `([\s\S]*?)`", source).group(1)
            conn.executescript(sql)


def init_harness_db(home: Path) -> None:
    init_db(home, "internal/core/harness_db.go")
