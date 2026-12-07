package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSavedSessionCatalogSelectors(t *testing.T) {
	dir := t.TempDir()
	for _, s := range []struct{ id, cwd, name string }{
		{"abc111", "/work/a", "shared"},
		{"abc222", "/work/b", "shared"},
		{"abc333", "/work/b", "other"},
	} {
		contents := fmt.Sprintf("{\"type\":\"session\",\"id\":%q,\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":%q}\n{\"type\":\"session_info\",\"id\":\"i\",\"timestamp\":\"t\",\"name\":%q}\n", s.id, s.cwd, s.name)
		if err := os.WriteFile(filepath.Join(dir, s.id+".jsonl"), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		selector, cwd, want string
		ambiguous           bool
	}{
		{"abc", "/work/a", "abc111", false},
		{"shared", "/work/a", "abc111", false},
		{"abc", "/work/b", "", true},
		{"shared", "/elsewhere", "", true},
		{"abc333", "/elsewhere", "abc333", false},
		{"shar", "/elsewhere", "", false},
	} {
		got, err := resolveSavedSession(dir, filepath.Join(dir, "archive"), tc.selector, tc.cwd)
		if tc.ambiguous {
			if err == nil || err.Error() != fmt.Sprintf("Ambiguous session selector %q", tc.selector) {
				t.Errorf("%q in %q: got %v, want ambiguous", tc.selector, tc.cwd, err)
			}
		} else if err != nil || (got == nil) != (tc.want == "") || (got != nil && got.ID != tc.want) {
			t.Errorf("%q in %q: got %+v (%v), want %q", tc.selector, tc.cwd, got, err, tc.want)
		}
	}
}
