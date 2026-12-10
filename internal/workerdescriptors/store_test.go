package workerdescriptors

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestStoreAndImport(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "daemon-workers", "socket", "one.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"n":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := importLegacy(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, area), "socket", "one.json")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Update(path, func(data []byte) ([]byte, error) {
				var v map[string]int
				if err := json.Unmarshal(data, &v); err != nil {
					return nil, err
				}
				v["n"]++
				return json.Marshal(v)
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	data, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]int
	if err = json.Unmarshal(data, &v); err != nil || v["n"] != 12 {
		t.Fatalf("%s: %v", data, err)
	}
	if err = WritePending(path, []byte(`{"sessionId":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if err = Delete(path); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadPending(path); !os.IsNotExist(err) {
		t.Fatalf("pending remains: %v", err)
	}
}
