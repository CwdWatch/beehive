package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionLabelAppendFieldOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"session","id":"s","timestamp":"t","cwd":"/"}` + "\n" + `{"type":"message","id":"m","timestamp":"t","message":{"role":"user","content":"hi"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	label := "checkpoint"
	if _, err = store.AppendLabelChange("m", &label); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AppendLabelChange("m", nil); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(saved)), "\n")
	for i, suffix := range []string{`"targetId":"m","label":"checkpoint"}`, `"targetId":"m","label":null}`} {
		if !strings.HasSuffix(lines[len(lines)-2+i], suffix) {
			t.Fatalf("label entry = %s; want suffix %s", lines[len(lines)-2+i], suffix)
		}
	}
}
