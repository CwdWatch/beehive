package cli

import (
	"os"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestReadHarnessEntriesProjection(t *testing.T) {
	dir := t.TempDir()
	path := core.GetHarnessStatePath(dir)
	fixture := `{"entries":{"unknown":false,"memory":{"z":{"id":"z","kind":"memory","title":"Z","content":"c"},"a":{"id":"a","kind":"memory","title":"A","content":"c"}},"prompt":{"p":{"id":"p","kind":"prompt","title":"P","content":"c","scope":"old","extra":42}}}}`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readHarnessEntries(dir, core.HarnessScopeGlobal)
	if err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"id": "p", "kind": "prompt", "title": "P", "content": "c", "scope": "global", "extra": float64(42)},
		{"id": "a", "kind": "memory", "title": "A", "content": "c", "scope": "global"},
		{"id": "z", "kind": "memory", "title": "Z", "content": "c", "scope": "global"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	for _, invalid := range []string{
		`{"entries":{"memory":null}}`,
		`{"entries":{"memory":{"a":{"id":"other","kind":"memory","title":"A","content":"c"}}}}`,
		`{"entries":{"memory":{"a":{"id":"a","kind":"memory","title":"A"}}}}`,
	} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readHarnessEntries(dir, core.HarnessScopeGlobal); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
