package core

import "github.com/csmoke66/beehive/internal/db"

func init() {
	db.Register(db.Migration{Area: "journals", Version: 1, SQL: `
 CREATE TABLE journals_recovery (journal TEXT NOT NULL, active_id TEXT NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(journal, active_id));
 CREATE TABLE journals_snapshots (journal TEXT NOT NULL, active_id TEXT NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(journal, active_id));
 CREATE TABLE journals_compaction (journal TEXT NOT NULL, active_id TEXT NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(journal, active_id));
 CREATE TABLE journals_orphans (journal TEXT NOT NULL, owner_pid INTEGER NOT NULL, pid INTEGER NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(journal, owner_pid, pid));
 CREATE TABLE journals_imported (journal TEXT PRIMARY KEY);
 `})
}
