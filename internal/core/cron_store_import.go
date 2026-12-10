package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.RegisterImporter(db.Importer{Area: "cron", Run: importCronFiles})
}

func importCronFiles(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, "session-artifacts")
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) && path == root {
			return nil
		}
		if err != nil {
			return err
		}
		if !entry.IsDir() && (entry.Name() == SessionScheduledJobsFilename || strings.HasPrefix(entry.Name(), SessionScheduledJobsFilename+".bak-")) {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range paths {
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		if filepath.Base(path) == SessionScheduledJobsFilename {
			state, err := readCronState(path)
			if err != nil {
				return err
			}
			sessionID := filepath.Base(filepath.Dir(path))
			if err := d.Tx(ctx, func(tx *sql.Tx) error {
				var imported int
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cron_imported_files WHERE path = ?`, rel).Scan(&imported); err != nil {
					return err
				}
				if imported != 0 {
					return nil
				}
				current, err := readCronDatabaseState(tx, sessionID)
				if err != nil {
					return err
				}
				if len(current.Jobs) == 0 {
					current.Jobs = state.Jobs
				} else {
					current.Jobs = mergeFreshCronJobs(current.Jobs, state.Jobs)
				}
				if len(current.Dispatches) == 0 {
					current.Dispatches = state.Dispatches
				} else {
					existing := make(map[string]bool, len(current.Dispatches))
					for _, dispatch := range current.Dispatches {
						existing[dispatch.ID] = true
					}
					for _, dispatch := range state.Dispatches {
						if !existing[dispatch.ID] {
							current.Dispatches = append(current.Dispatches, dispatch)
							existing[dispatch.ID] = true
						}
					}
				}
				if err := writeCronDatabaseState(tx, sessionID, current); err != nil {
					return err
				}
				_, err = tx.ExecContext(ctx, `INSERT INTO cron_imported_files(path) VALUES (?)`, rel)
				return err
			}); err != nil {
				return fmt.Errorf("import %s: %w", path, err)
			}
		}
		dst := filepath.Join(db.LegacyDir(home, "cron"), rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := os.Rename(path, dst); err != nil {
			return err
		}
	}
	return nil
}
