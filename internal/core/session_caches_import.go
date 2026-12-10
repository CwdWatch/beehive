package core

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.RegisterImporter(db.Importer{Area: "session_caches", Run: importSessionCaches})
}

// importSessionCaches preserves obsolete derived files without importing their contents.
func importSessionCaches(ctx context.Context, home string, _ *db.DB) error {
	root := filepath.Join(home, "sessions")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".window-cache.json") && !strings.HasSuffix(entry.Name(), ".info-cache.json")) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(db.LegacyDir(home, "session_caches"), "sessions", rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		return os.Rename(path, dst)
	})
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
