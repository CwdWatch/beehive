package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalCatalogRejectsInvalidEnvelope(t *testing.T) {
	for _, content := range []string{`{"version":1,"entries":[],"unexpected":true}`, `{"version":1}`, `{"version":1,"entries":null}`} {
		t.Run(content, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "catalog.json")
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadLocalServiceCatalog(path, nil); err == nil {
				t.Fatalf("accepted invalid envelope %s", content)
			}
		})
	}
}
