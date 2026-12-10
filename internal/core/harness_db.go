package core

import "github.com/csmoke66/beehive/internal/db"

// Continual harness state. scope is 'global', 'group:<name>' or
// 'local:<session id>'. Entries keep their JSON object in payload; kind and
// id are the entry's own kind and id. Refinement events recorded in harness
// state live in harness_refinements, one row per event.
func init() {
	db.Register(db.Migration{Area: "harness", Version: 1, SQL: `
CREATE TABLE harness_entries (
	scope TEXT NOT NULL,
	kind TEXT NOT NULL,
	id TEXT NOT NULL,
	payload TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (scope, kind, id)
) WITHOUT ROWID;
CREATE TABLE harness_refinements (
	scope TEXT NOT NULL,
	seq INTEGER NOT NULL,
	id TEXT NOT NULL,
	payload TEXT NOT NULL,
	PRIMARY KEY (scope, seq)
) WITHOUT ROWID;
CREATE UNIQUE INDEX harness_refinements_id ON harness_refinements(scope, id);
`})
}
