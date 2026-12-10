package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/db"
)

func init() { db.RegisterImporter(db.Importer{Area: "ledger_telemetry", Run: importRemovedTelemetry}) }
func importRemovedTelemetry(_ context.Context, home string, _ *db.DB) error {
	for _, name := range []string{"telemetry.json", "telemetry.jsonl"} {
		src := filepath.Join(home, name)
		if _, err := os.Lstat(src); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		dir := db.LegacyDir(home, "ledger_telemetry")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		dst := filepath.Join(dir, name)
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("legacy telemetry already exists: %s", dst)
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	return nil
}
