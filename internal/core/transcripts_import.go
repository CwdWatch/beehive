package core

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() { db.RegisterImporter(db.Importer{Area: "sessions", Run: importTranscripts}) }

// importTranscripts commits batches before archiving their source files. An
// interrupted import can safely repeat a committed batch without replacing a
// transcript that has since been updated.
func importTranscripts(ctx context.Context, home string, d *db.DB) error {
	var paths []string
	for _, root := range []string{"sessions", "session-artifacts"} {
		base := filepath.Join(home, root)
		err := filepath.WalkDir(base, func(path string, ent os.DirEntry, err error) error {
			if os.IsNotExist(err) && path == base {
				return nil
			}
			if err != nil {
				return err
			}
			if !ent.IsDir() && ent.Type().IsRegular() && strings.HasSuffix(ent.Name(), ".jsonl") && ent.Name() != "inbox.jsonl" && ent.Name() != "semantic-edges.jsonl" {
				paths = append(paths, path)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	const batchSize = 100
	for start := 0; start < len(paths); start += batchSize {
		end := min(start+batchSize, len(paths))
		batch := paths[start:end]
		var sessionIDs []string
		if err := d.Tx(ctx, func(tx *sql.Tx) error {
			session, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO sessions (id,parent_id,cwd,created_at,updated_at,header) VALUES (?,?,?,?,?,?)`)
			if err != nil {
				return err
			}
			defer session.Close()
			entry, err := tx.PrepareContext(ctx, `INSERT INTO session_entries (session_id,seq,entry_id,type,line) VALUES (?,?,?,?,?)`)
			if err != nil {
				return err
			}
			defer entry.Close()
			update, err := tx.PrepareContext(ctx, `UPDATE sessions SET updated_at=? WHERE id=? AND updated_at<?`)
			if err != nil {
				return err
			}
			defer update.Close()
			for _, path := range batch {
				if err := importTranscriptFile(ctx, path, tx, session, entry, update, &sessionIDs); err != nil {
					return fmt.Errorf("import %s: %w", path, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, id := range sessionIDs {
			if err := PrecomputeWindow(OpenTranscripts(d), id); err != nil {
				return fmt.Errorf("precompute window %s: %w", id, err)
			}
		}
		for _, path := range batch {
			rel, err := filepath.Rel(home, path)
			if err != nil {
				return err
			}
			dest := filepath.Join(db.LegacyDir(home, "sessions"), rel)
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return err
			}
			if err := os.Rename(path, dest); err != nil {
				return err
			}
		}
	}
	return nil
}

func importTranscriptFile(ctx context.Context, path string, tx *sql.Tx, session, entry, update *sql.Stmt, sessionIDs *[]string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	first, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	first = strings.TrimSuffix(strings.TrimSuffix(first, "\n"), "\r")
	var meta lineMeta
	if err := json.Unmarshal([]byte(first), &meta); err != nil {
		return fmt.Errorf("invalid first line: %w", err)
	}
	header := first
	pending := ""
	if meta.Type != "session" || meta.ID == nil || *meta.ID == "" {
		id := SessionIDFromRef(path)
		headerBytes, err := json.Marshal(map[string]string{"type": "session", "id": id, "timestamp": meta.Timestamp, "cwd": ""})
		if err != nil {
			return err
		}
		header = string(headerBytes)
		pending = first
		meta = lineMeta{ID: &id, Type: "session", Timestamp: meta.Timestamp}
		slog.Warn("session transcript has no header; synthesized one", "path", path, "id", id)
	}
	id := *meta.ID
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO session_dirs (session_id, session_dir) VALUES (?, ?)`, id, filepath.Dir(path)); err != nil {
		return err
	}
	result, err := session.ExecContext(ctx, id, meta.parentID(), meta.CWD, meta.Timestamp, meta.Timestamp, header)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	*sessionIDs = append(*sessionIDs, id)
	if n == 0 {
		return nil
	}
	var seq int64
	last := meta.Timestamp
	for {
		line, readErr := "", error(nil)
		if pending != "" {
			line, pending = pending, ""
		} else {
			line, readErr = r.ReadString('\n')
		}
		if readErr != nil && readErr != io.EOF {
			return readErr
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line != "" {
			var m lineMeta
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				return fmt.Errorf("invalid entry %d: %w", seq+1, err)
			}
			seq++
			if _, err := entry.ExecContext(ctx, id, seq, m.ID, m.Type, line); err != nil {
				return err
			}
			if m.Timestamp > last {
				last = m.Timestamp
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	if last != meta.Timestamp {
		_, err = update.ExecContext(ctx, last, id, last)
	}
	return err
}
