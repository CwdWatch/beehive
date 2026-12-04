package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestrictFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestrictFile(p); err != nil {
		t.Fatal(err)
	}
	s, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	if s.Mode().Perm() != 0600 {
		t.Fatalf("mode %o", s.Mode().Perm())
	}
}
