package daemon

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.RegisterImporter(db.Importer{Area: "journals", Run: importJournals})
}

func journalHome() (string, error) {
	dir := os.Getenv("BEEHIVE_CODING_AGENT_DIR")
	if dir == "" || dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		switch {
		case dir == "":
			dir = filepath.Join(home, ".beehive")
		case dir == "~":
			dir = home
		default:
			dir = filepath.Join(home, dir[2:])
		}
	}
	return filepath.Abs(dir)
}

func journalKey(home, path string) (string, error) {
	key, err := filepath.Rel(filepath.Join(home, "daemon-workers"), path)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(key), nil
}

func importJournals(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, "daemon-workers")
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if os.IsNotExist(err) && path == root {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if strings.HasSuffix(name, RecoveryJournalSuffix) || strings.HasSuffix(name, OrphanJournalSuffix) || name == "compaction-supervision.jsonl" || strings.HasSuffix(name, ".writer-lock") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		for _, path := range paths {
			key, err := journalKey(home, path)
			if err != nil {
				return err
			}
			var n int
			if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM journals_imported WHERE journal=?", key).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				continue
			}
			switch {
			case strings.HasSuffix(path, RecoveryJournalSuffix):
				records, err := parseLegacyWorkerRecords(path)
				if err != nil {
					return err
				}
				for id, record := range records {
					b, err := json.Marshal(record)
					if err != nil {
						return err
					}
					if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO journals_recovery VALUES(?,?,?)", key, id, string(b)); err != nil {
						return err
					}
				}
				snapshots, err := readLegacyQueueSnapshots(path)
				if err != nil {
					return err
				}
				for id, record := range snapshots {
					b, err := json.Marshal(record)
					if err != nil {
						return err
					}
					if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO journals_snapshots VALUES(?,?,?)", key, id, string(b)); err != nil {
						return err
					}
				}
			case strings.HasSuffix(path, OrphanJournalSuffix):
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				scanner := bufio.NewScanner(f)
				scanner.Buffer(make([]byte, 4096), 4*1024*1024)
				for scanner.Scan() {
					var rec struct {
						Version    int             `json:"version"`
						Owner      *int            `json:"ownerPid"`
						PID        int             `json:"pid"`
						Active     *bool           `json:"active"`
						RecordedAt *string         `json:"recordedAt"`
						KernelPID  json.RawMessage `json:"kernelPid"`
						StartID    json.RawMessage `json:"processStartId"`
					}
					if json.Unmarshal(scanner.Bytes(), &rec) != nil || rec.Version != 1 || rec.Owner == nil || rec.PID <= 0 || rec.Active == nil || rec.RecordedAt == nil {
						continue
					}
					var kernelPID *int
					var startID *string
					if json.Unmarshal(rec.KernelPID, &kernelPID) != nil {
						kernelPID = nil
					}
					if json.Unmarshal(rec.StartID, &startID) != nil {
						startID = nil
					}
					payload, err := json.Marshal(struct {
						Version    int     `json:"version"`
						Owner      int     `json:"ownerPid"`
						PID        int     `json:"pid"`
						Active     bool    `json:"active"`
						RecordedAt string  `json:"recordedAt"`
						KernelPID  *int    `json:"kernelPid,omitempty"`
						StartID    *string `json:"processStartId,omitempty"`
					}{rec.Version, *rec.Owner, rec.PID, *rec.Active, *rec.RecordedAt, kernelPID, startID})
					if err != nil {
						f.Close()
						return err
					}
					if _, err = tx.ExecContext(ctx, "INSERT INTO journals_orphans VALUES(?,?,?,?) ON CONFLICT(journal,owner_pid,pid) DO UPDATE SET payload=excluded.payload", key, *rec.Owner, rec.PID, string(payload)); err != nil {
						f.Close()
						return err
					}
				}
				err = scanner.Err()
				closeErr := f.Close()
				if err != nil {
					return err
				}
				if closeErr != nil {
					return closeErr
				}
			case filepath.Base(path) == "compaction-supervision.jsonl":
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				lines, err := decodeJournalLines(data)
				if err != nil {
					return err
				}
				for _, line := range lines {
					var rec TerminalCompactionRecord
					if json.Unmarshal(line, &rec) != nil || rec.ActiveSessionID == "" {
						continue
					}
					if _, err = tx.ExecContext(ctx, "INSERT INTO journals_compaction VALUES(?,?,?) ON CONFLICT(journal,active_id) DO UPDATE SET payload=excluded.payload", key, rec.ActiveSessionID, string(line)); err != nil {
						return err
					}
				}
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO journals_imported VALUES(?)", key); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range paths {
		key, err := journalKey(home, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(db.LegacyDir(home, "journals"), filepath.FromSlash(key))
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if _, err = os.Stat(dest); err == nil {
			return fmt.Errorf("journal archive already exists: %s", dest)
		} else if !os.IsNotExist(err) {
			return err
		}
		if err = os.Rename(path, dest); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func openJournalDB(home, path string) (*db.DB, string, error) {
	d, err := db.OpenHome(home)
	if err != nil {
		return nil, "", err
	}
	key, err := journalKey(home, path)
	return d, key, err
}

func parseWorkerRecords(home, path string) (map[string]WorkerRecoveryRecord, error) {
	d, key, err := openJournalDB(home, path)
	if err != nil {
		return nil, err
	}
	rows, err := d.Query("SELECT active_id,payload FROM journals_recovery WHERE journal=?", key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]WorkerRecoveryRecord{}
	for rows.Next() {
		var id, payload string
		if err = rows.Scan(&id, &payload); err != nil {
			return nil, err
		}
		var rec WorkerRecoveryRecord
		if err = json.Unmarshal([]byte(payload), &rec); err != nil {
			return nil, err
		}
		result[id] = rec
	}
	return result, rows.Err()
}

func readQueueSnapshots(home, path string) (map[string]WorkerQueueSnapshotRecord, error) {
	d, key, err := openJournalDB(home, path)
	if err != nil {
		return nil, err
	}
	rows, err := d.Query("SELECT active_id,payload FROM journals_snapshots WHERE journal=?", key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]WorkerQueueSnapshotRecord{}
	for rows.Next() {
		var id, payload string
		if err = rows.Scan(&id, &payload); err != nil {
			return nil, err
		}
		var rec WorkerQueueSnapshotRecord
		if err = json.Unmarshal([]byte(payload), &rec); err != nil {
			return nil, err
		}
		result[id] = rec
	}
	return result, rows.Err()
}

func (j *WorkerRecoveryJournal) update(id string, change func(WorkerRecoveryRecord) WorkerRecoveryRecord) error {
	d, key, err := openJournalDB(j.home, j.path)
	if err != nil {
		return err
	}
	var record WorkerRecoveryRecord
	err = d.Tx(context.Background(), func(tx *sql.Tx) error {
		var payload string
		err := tx.QueryRow("SELECT payload FROM journals_recovery WHERE journal=? AND active_id=?", key, id).Scan(&payload)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			if err = json.Unmarshal([]byte(payload), &record); err != nil {
				return err
			}
		}
		record = change(record)
		b, err := json.Marshal(record)
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO journals_recovery VALUES(?,?,?) ON CONFLICT(journal,active_id) DO UPDATE SET payload=excluded.payload", key, id, string(b))
		return err
	})
	if err == nil {
		j.latest[id] = record
	}
	return err
}

// DeleteWorkerRecoveryJournal forgets a retired worker's recovery journal so
// a later supervisor does not replay it.
func DeleteWorkerRecoveryJournal(home, path string) error {
	d, key, err := openJournalDB(home, path)
	if err != nil {
		return err
	}
	return d.Tx(context.Background(), func(tx *sql.Tx) error {
		for _, table := range []string{"journals_recovery", "journals_snapshots", "journals_compaction"} {
			if _, err := tx.Exec(`DELETE FROM `+table+` WHERE journal = ?`, key); err != nil {
				return err
			}
		}
		return nil
	})
}
