package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWindowSnapshotReopensEmptyLeaf(t *testing.T) {
	for _, model := range []string{"", `{"type":"model_change","id":"model","parentId":null,"provider":"p","modelId":"m","timestamp":"2026-01-01T00:00:00Z"}` + "\n"} {
		t.Run(map[bool]string{true: "model", false: "no_model"}[model != ""], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			parent := "null"
			if model != "" {
				parent = `"model"`
			}
			data := `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}` + "\n" + model + `{"type":"custom","id":"","parentId":` + parent + `,"customType":"test","timestamp":"2026-01-01T00:00:00Z"}` + "\n"
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			cold, err := openWindow(path)
			if err != nil || cold == nil {
				t.Fatalf("cold open: %v", err)
			}
			for _, disk := range []bool{false, true} {
				if disk {
					evictLiveWindowSnapshot(path)
				}
				warm, err := openWindow(path)
				if err != nil || warm == nil {
					t.Fatalf("warm open: %v", err)
				}
				if !warm.reads.CacheHit || warm.LeafID() != "" || !reflect.DeepEqual(warm.settings, cold.settings) {
					t.Fatalf("disk=%t reads=%+v leaf=%q settings=%+v cold=%+v", disk, warm.reads, warm.LeafID(), warm.settings, cold.settings)
				}
			}
			evictLiveWindowSnapshot(path)
		})
	}
}
