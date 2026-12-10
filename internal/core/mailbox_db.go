package core

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "mailbox", Version: 1, SQL: `
 CREATE TABLE mailbox_events (seq INTEGER PRIMARY KEY, session_id TEXT NOT NULL, action TEXT NOT NULL, payload TEXT NOT NULL);
 CREATE INDEX mailbox_events_session ON mailbox_events(session_id, seq);
 CREATE TABLE mailbox_ids (session_id TEXT NOT NULL, input_id TEXT NOT NULL, PRIMARY KEY(session_id, input_id));
 CREATE TABLE mailbox_imports (session_id TEXT PRIMARY KEY);
 `})
	db.RegisterImporter(db.Importer{Area: "mailbox", Run: importMailboxes})
}

func appendMailboxRecord(d *db.DB, sessionID string, r mailboxRecord) error {
	return d.Tx(context.Background(), func(tx *sql.Tx) error { return insertMailboxRecord(tx, sessionID, r) })
}

func insertMailboxRecord(tx *sql.Tx, sessionID string, r mailboxRecord) error {
	var ids []string
	switch r.Action {
	case "accepted", "replaced", "settled":
		if r.Action == "settled" {
			ids = append(ids, r.ID)
		} else if r.Input != nil {
			ids = append(ids, r.Input.ID)
		}
	case "accepted_batch":
		for _, item := range r.Inputs {
			ids = append(ids, item.ID)
		}
	case "discarded":
		if _, err := tx.Exec(`DELETE FROM mailbox_ids WHERE session_id=? AND input_id=?`, sessionID, r.ID); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if _, err := tx.Exec(`INSERT INTO mailbox_ids(session_id,input_id) VALUES (?,?)`, sessionID, id); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO mailbox_events(session_id,action,payload) VALUES (?,?,?)`, sessionID, r.Action, string(payload))
	return err
}

type legacyMailboxLine struct {
	Record   json.RawMessage `json:"record"`
	Checksum string          `json:"checksum"`
}

func importMailboxes(ctx context.Context, home string, d *db.DB) error {
	for _, name := range []string{"sessions", "session-artifacts"} {
		root := filepath.Join(home, name)
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if errors.Is(walkErr, os.ErrNotExist) && path == root {
				return nil
			}
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl.mailbox") {
				return nil
			}
			sessionFile, err := os.Open(strings.TrimSuffix(path, ".mailbox"))
			if errors.Is(err, os.ErrNotExist) {
				rel, relErr := filepath.Rel(home, path)
				if relErr != nil {
					return relErr
				}
				dest := filepath.Join(db.LegacyDir(home, "mailbox"), "orphans", rel)
				if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
					return err
				}
				if err := os.Rename(path, dest); err != nil {
					return err
				}
				fmt.Fprintf(os.Stderr, "beehive: archived orphan mailbox %s (session log missing)\n", path)
				return nil
			}
			if err != nil {
				return err
			}
			headerLine, err := bufio.NewReader(sessionFile).ReadBytes('\n')
			closeErr := sessionFile.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			var header struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(headerLine, &header); err != nil {
				return fmt.Errorf("session header %s: %w", path, err)
			}
			if header.ID == "" {
				return fmt.Errorf("session header %s has no id", path)
			}
			sessionID := header.ID
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			var records []mailboxRecord
			m := &Mailbox{pending: map[string]Input{}, seen: map[string]string{}, imports: map[string]bool{}, notified: map[string]bool{}}
			reader := bufio.NewReader(f)
			for lineNo := 1; ; lineNo++ {
				line, err := reader.ReadBytes('\n')
				if err == io.EOF {
					break
				}
				if err != nil {
					f.Close()
					return err
				}
				var envelope legacyMailboxLine
				if err := json.Unmarshal(line, &envelope); err != nil {
					f.Close()
					return fmt.Errorf("%s:%d: %w", path, lineNo, err)
				}
				sum := sha256.Sum256(envelope.Record)
				if hex.EncodeToString(sum[:]) != envelope.Checksum {
					f.Close()
					return fmt.Errorf("%s:%d: checksum mismatch", path, lineNo)
				}
				var record mailboxRecord
				if err := json.Unmarshal(envelope.Record, &record); err != nil {
					f.Close()
					return err
				}
				if err := m.apply(record); err != nil {
					f.Close()
					return fmt.Errorf("%s:%d: %w", path, lineNo, err)
				}
				records = append(records, record)
			}
			if err := f.Close(); err != nil {
				return err
			}
			if err := d.Tx(ctx, func(tx *sql.Tx) error {
				res, err := tx.Exec(`INSERT OR IGNORE INTO mailbox_imports(session_id) VALUES (?)`, sessionID)
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return err
				}
				if n == 0 {
					return nil
				}
				for _, record := range records {
					if err := insertMailboxRecord(tx, sessionID, record); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
			rel, err := filepath.Rel(home, path)
			if err != nil {
				return err
			}
			dest := filepath.Join(db.LegacyDir(home, "mailbox"), rel)
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return err
			}
			return os.Rename(path, dest)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
