package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "workflows", Version: 1, SQL: `
 CREATE TABLE workflows (name TEXT PRIMARY KEY, definition TEXT NOT NULL, installed_sha256 TEXT NOT NULL DEFAULT '');
 CREATE TABLE agent_view_groups (session_id TEXT PRIMARY KEY, label TEXT NOT NULL);
 `})
	db.RegisterImporter(db.Importer{Area: "workflows", Run: importWorkflowFiles})
}

func importWorkflowFiles(ctx context.Context, home string, d *db.DB) error {
	for _, spec := range []struct {
		dir    string
		groups bool
	}{{"workflows", false}, {"agents-view-groups", true}} {
		src := filepath.Join(home, spec.dir)
		entries, err := os.ReadDir(src)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		hashes := map[string]string{}
		if !spec.groups {
			b, err := os.ReadFile(filepath.Join(src, ".installed.sha256"))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			for _, line := range strings.Split(string(b), "\n") {
				fields := strings.Fields(line)
				if len(fields) == 2 {
					hashes[fields[1]] = fields[0]
				}
			}
		}
		err = d.Tx(ctx, func(tx *sql.Tx) error {
			for _, entry := range entries {
				if !entry.Type().IsRegular() {
					continue
				}
				name := entry.Name()
				b, err := os.ReadFile(filepath.Join(src, name))
				if err != nil {
					return err
				}
				if spec.groups {
					if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_view_groups(session_id,label) VALUES(?,?)`, name, string(b)); err != nil {
						return err
					}
					continue
				}
				if !strings.HasSuffix(name, ".json") || !validWorkflowName(strings.TrimSuffix(name, ".json")) {
					continue
				}
				if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO workflows(name,definition,installed_sha256) VALUES(?,?,?)`, strings.TrimSuffix(name, ".json"), string(b), hashes[name]); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		dest := filepath.Join(db.LegacyDir(home, "workflows"), spec.dir)
		if err = os.MkdirAll(dest, 0700); err != nil {
			return err
		}
		for _, entry := range entries {
			if err = os.Rename(filepath.Join(src, entry.Name()), filepath.Join(dest, entry.Name())); err != nil {
				return fmt.Errorf("archive %s: %w", entry.Name(), err)
			}
		}
		if err = os.Remove(src); err != nil {
			return err
		}
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	return seedPackagedWorkflows(ctx, d, filepath.Join(filepath.Dir(executable), "workflows"))
}

func seedPackagedWorkflows(ctx context.Context, d *db.DB, dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return d.Tx(ctx, func(tx *sql.Tx) error {
		for _, entry := range entries {
			filename := entry.Name()
			name := strings.TrimSuffix(filename, ".json")
			if !entry.Type().IsRegular() || !strings.HasSuffix(filename, ".json") || !validWorkflowName(name) {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, filename))
			if err != nil {
				return err
			}
			hash := sha256.Sum256(data)
			nextHash := hex.EncodeToString(hash[:])
			var current, oldHash string
			err = tx.QueryRowContext(ctx, `SELECT definition, installed_sha256 FROM workflows WHERE name=?`, name).Scan(&current, &oldHash)
			if err == sql.ErrNoRows {
				_, err = tx.ExecContext(ctx, `INSERT INTO workflows(name,definition,installed_sha256) VALUES(?,?,?)`, name, string(data), nextHash)
				if err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			currentHash := sha256.Sum256([]byte(current))
			if hex.EncodeToString(currentHash[:]) == nextHash || (oldHash != "" && hex.EncodeToString(currentHash[:]) == oldHash) {
				if _, err = tx.ExecContext(ctx, `UPDATE workflows SET definition=?, installed_sha256=? WHERE name=?`, string(data), nextHash, name); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ReadAgentViewGroup returns the label associated with a root session.
func ReadAgentViewGroup(home, id string) (string, error) {
	d, err := db.OpenHome(home)
	if err != nil {
		return "", err
	}
	var label string
	err = d.QueryRow(`SELECT label FROM agent_view_groups WHERE session_id=?`, id).Scan(&label)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return label, err
}
