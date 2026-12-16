package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "sessions", Version: 6, SQL: `ALTER TABLE sessions ADD COLUMN replacement INTEGER NOT NULL DEFAULT 0`})
	db.Register(db.Migration{Area: "sessions", Version: 4, SQL: `CREATE TABLE session_dirs (session_id TEXT PRIMARY KEY, session_dir TEXT NOT NULL)`})
	db.Register(db.Migration{Area: "sessions", Version: 5, SQL: `ALTER TABLE session_info_stats ADD COLUMN summary TEXT NOT NULL DEFAULT ''`})
	db.Register(db.Migration{Area: "sessions", Version: 3, SQL: `CREATE TABLE session_info_stats (session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE, through_seq INTEGER NOT NULL, info TEXT NOT NULL)`})
	db.Register(db.Migration{Area: "sessions", Version: 1, SQL: `
CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	parent_id TEXT,
	cwd TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	header TEXT NOT NULL
);
CREATE INDEX sessions_parent ON sessions(parent_id);
CREATE INDEX sessions_updated ON sessions(updated_at);
CREATE TABLE session_entries (
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	seq INTEGER NOT NULL,
	entry_id TEXT,
	type TEXT NOT NULL DEFAULT '',
	line TEXT NOT NULL,
	PRIMARY KEY (session_id, seq)
) WITHOUT ROWID;
CREATE INDEX session_entries_entry ON session_entries(session_id, entry_id);
CREATE INDEX session_entries_type ON session_entries(session_id, type, seq);
`}, db.Migration{Area: "sessions", Version: 2, SQL: `
CREATE TABLE session_window_stats (
 session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
 through_seq INTEGER NOT NULL,
 stats TEXT NOT NULL
);`})
}

// ErrNoTranscript reports a session id with no stored transcript.
var ErrNoTranscript = errors.New("no transcript for session")

// Transcripts stores session transcripts as the same JSON lines the session
// files held: one row per entry, ordered by seq, with the header line kept on
// the sessions row. Readers keep parsing lines exactly as before.
type Transcripts struct{ d *db.DB }

// OpenTranscripts returns the transcript store of an open database.
func OpenTranscripts(d *db.DB) *Transcripts { return &Transcripts{d: d} }

// RegisterSessionDir records where a session's legacy transcript would live.
func (t *Transcripts) RegisterSessionDir(ctx context.Context, sessionID, dir string) error {
	_, err := t.d.ExecContext(ctx, `INSERT OR IGNORE INTO session_dirs (session_id, session_dir) VALUES (?, ?)`, sessionID, dir)
	return err
}

// SavedRootIDs returns the top-level sessions of the saved-session list, most
// recently updated first. A fork names its source as parent but has explicit
// depth zero. Legacy children lack depth. Sessions in artifact directories
// (tool and test leftovers) were never part of the list.
func (t *Transcripts) SavedRootIDs(ctx context.Context) ([]string, error) {
	artifacts := filepath.Join(filepath.Dir(t.d.Path), "session-artifacts") + string(filepath.Separator)
	rows, err := t.d.QueryContext(ctx, `SELECT s.id FROM sessions s
		LEFT JOIN session_dirs d ON d.session_id = s.id
		WHERE (s.parent_id IS NULL OR CASE WHEN json_valid(s.header) THEN s.header -> '$.rlmDepth' = '0' END)
		  AND COALESCE(substr(d.session_dir, 1, length(?)), '') <> ?
		ORDER BY s.updated_at DESC`, artifacts, artifacts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Database returns the database backing this transcript store.
func (t *Transcripts) Database() *db.DB { return t.d }

type lineMeta struct {
	ID        *string `json:"id"`
	Type      string  `json:"type"`
	ParentSID *string `json:"parentSession"`
	CWD       string  `json:"cwd"`
	Timestamp string  `json:"timestamp"`
}

func (m lineMeta) parentID() *string {
	if m.ParentSID == nil || *m.ParentSID == "" {
		return nil
	}
	id := SessionIDFromRef(*m.ParentSID)
	return &id
}

// Create stores a new session from its header line. Creating an existing
// session id fails.
func (t *Transcripts) Create(ctx context.Context, sessionID, header string) error {
	var meta lineMeta
	_ = json.Unmarshal([]byte(header), &meta)
	_, err := t.d.ExecContext(ctx, `INSERT INTO sessions (id, parent_id, cwd, created_at, updated_at, header) VALUES (?, ?, ?, ?, ?, ?)`,
		sessionID, meta.parentID(), meta.CWD, meta.Timestamp, meta.Timestamp, header)
	return err
}

// Append adds entry lines after the current last entry in one transaction.
func (t *Transcripts) Append(ctx context.Context, sessionID string, lines ...string) error {
	if len(lines) == 0 {
		return nil
	}
	return t.d.Tx(ctx, func(tx *sql.Tx) error { return appendLines(ctx, tx, sessionID, lines) })
}

// AppendUnique appends a line only if its entry ID is not already present.
func (t *Transcripts) AppendUnique(ctx context.Context, sessionID, entryID, line string) error {
	return t.d.Tx(ctx, func(tx *sql.Tx) error {
		var existing int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM session_entries WHERE session_id = ? AND entry_id = ? LIMIT 1`, sessionID, entryID).Scan(&existing)
		if err == nil {
			return errors.New("transcript entry ID already exists")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return appendLines(ctx, tx, sessionID, []string{line})
	})
}

// Replace swaps all entry lines of a session in one transaction (the old
// whole-file rewrite).
func (t *Transcripts) Replace(ctx context.Context, sessionID, header string, lines []string) error {
	return t.d.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET header = ?, replacement = replacement + 1 WHERE id = ?`, header, sessionID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var meta lineMeta
			_ = json.Unmarshal([]byte(header), &meta)
			if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, parent_id, cwd, created_at, updated_at, header) VALUES (?, ?, ?, ?, ?, ?)`,
				sessionID, meta.parentID(), meta.CWD, meta.Timestamp, meta.Timestamp, header); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_info_stats WHERE session_id = ?`, sessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_window_stats WHERE session_id = ?`, sessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_entries WHERE session_id = ?`, sessionID); err != nil {
			return err
		}
		return appendLines(ctx, tx, sessionID, lines)
	})
}

func appendLines(ctx context.Context, tx *sql.Tx, sessionID string, lines []string) error {
	var next int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM session_entries WHERE session_id = ?`, sessionID).Scan(&next); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO session_entries (session_id, seq, entry_id, type, line) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	last := ""
	for i, line := range lines {
		var meta lineMeta
		_ = json.Unmarshal([]byte(line), &meta)
		if _, err := stmt.ExecContext(ctx, sessionID, next+int64(i), meta.ID, meta.Type, line); err != nil {
			return err
		}
		if meta.Timestamp != "" {
			last = meta.Timestamp
		}
	}
	if last != "" {
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ? WHERE id = ? AND updated_at < ?`, last, sessionID, last)
	}
	return err
}

// Header returns the header line of a session.
func (t *Transcripts) Header(ctx context.Context, sessionID string) (string, error) {
	var header string
	err := t.d.QueryRowContext(ctx, `SELECT header FROM sessions WHERE id = ?`, sessionID).Scan(&header)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoTranscript
	}
	return header, err
}

// Lines returns entry lines with seq > afterSeq in order, with the seq of
// the last one returned (afterSeq when none).
func (t *Transcripts) Lines(ctx context.Context, sessionID string, afterSeq int64) ([]string, int64, error) {
	rows, err := t.d.QueryContext(ctx, `SELECT seq, line FROM session_entries WHERE session_id = ? AND seq > ? ORDER BY seq`, sessionID, afterSeq)
	if err != nil {
		return nil, afterSeq, err
	}
	defer rows.Close()
	var lines []string
	last := afterSeq
	for rows.Next() {
		var line string
		if err := rows.Scan(&last, &line); err != nil {
			return nil, afterSeq, err
		}
		lines = append(lines, line)
	}
	return lines, last, rows.Err()
}

// Tail returns the last n entry lines in order and the seq of the first one.
func (t *Transcripts) Tail(ctx context.Context, sessionID string, n int) ([]string, int64, error) {
	rows, err := t.d.QueryContext(ctx, `SELECT seq, line FROM (SELECT seq, line FROM session_entries WHERE session_id = ? ORDER BY seq DESC LIMIT ?) ORDER BY seq`, sessionID, n)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var lines []string
	var first int64
	for rows.Next() {
		var seq int64
		var line string
		if err := rows.Scan(&seq, &line); err != nil {
			return nil, 0, err
		}
		if lines == nil {
			first = seq
		}
		lines = append(lines, line)
	}
	return lines, first, rows.Err()
}

// SessionRow is one stored session for listing.
type SessionRow struct {
	ID, CWD, CreatedAt, UpdatedAt, Header string
	ParentID                              *string
	Entries                               int64
}

// List returns stored sessions, most recently updated first. A non-nil
// parent limits the result to that parent's children.
func (t *Transcripts) List(ctx context.Context, parent *string) ([]SessionRow, error) {
	q := `SELECT s.id, s.parent_id, s.cwd, s.created_at, s.updated_at, s.header, (SELECT COALESCE(MAX(seq), 0) FROM session_entries e WHERE e.session_id = s.id) FROM sessions s`
	var args []any
	if parent != nil {
		q += ` WHERE s.parent_id = ?`
		args = append(args, *parent)
	}
	rows, err := t.d.QueryContext(ctx, q+` ORDER BY s.updated_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRow
	for rows.Next() {
		var r SessionRow
		if err := rows.Scan(&r.ID, &r.ParentID, &r.CWD, &r.CreatedAt, &r.UpdatedAt, &r.Header, &r.Entries); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Delete removes a session and its per-session state atomically.
func (t *Transcripts) Delete(ctx context.Context, sessionID string) error {
	return t.d.Tx(ctx, func(tx *sql.Tx) error {
		for _, query := range []string{
			`DELETE FROM mailbox_events WHERE session_id = ?`,
			`DELETE FROM mailbox_ids WHERE session_id = ?`,
			`DELETE FROM mailbox_imports WHERE session_id = ?`,
			`DELETE FROM session_dirs WHERE session_id = ?`,
			`DELETE FROM workflow_run_policies WHERE session_id = ?`,
			`DELETE FROM session_subagent_policies WHERE session_id = ?`,
			`DELETE FROM session_prompt_segments WHERE session_id = ?`,
			`DELETE FROM sessions WHERE id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, query, sessionID); err != nil {
				return err
			}
		}
		return nil
	})
}

// TranscriptsForHome opens the transcript store in a Beehive home directory.
func TranscriptsForHome(home string) (*Transcripts, error) {
	d, err := db.OpenHome(home)
	if err != nil {
		return nil, err
	}
	return OpenTranscripts(d), nil
}

// SessionIDFromRef turns a session reference into a session id: a bare id is
// returned as is; a legacy path '<dir>/<id>.jsonl' or '<time>_<id>.jsonl'
// yields <id>.
func SessionIDFromRef(ref string) string {
	base := strings.TrimSuffix(filepath.Base(ref), ".jsonl")
	if i := strings.LastIndex(base, "_"); i >= 0 {
		base = base[i+1:]
	}
	return base
}
