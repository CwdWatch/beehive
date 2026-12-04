package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSearchSessionContent(t *testing.T) {
	dir := t.TempDir()
	rows := map[string]string{
		"one":  `{"type":"session","id":"one","timestamp":"x","cwd":"/tmp"}` + "\n" + `{"type": "message", "message":{"role":"user","content":"Bump the Backoff ceiling"}}` + "\n",
		"tool": `{"type":"session","id":"tool","timestamp":"x","cwd":"/tmp"}` + "\n" + `{"type":"message","message":{"role":"toolResult","content":"backoff"}}` + "\n",
	}
	for id, data := range rows {
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := SearchSessionContent(dir, " BACKOFF ")
	if len(got) != 1 || got[0] != "one" {
		t.Fatalf("hits=%v", got)
	}
	if got := SearchSessionContent(dir, " "); len(got) != 0 {
		t.Fatalf("empty hits=%v", got)
	}
}
