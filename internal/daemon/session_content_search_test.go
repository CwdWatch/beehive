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
	got := searchSessionContent(dir, " BACKOFF ")
	if len(got) != 1 || got[0] != "one" {
		t.Fatalf("hits=%v", got)
	}
	if got := searchSessionContent(dir, " "); len(got) != 0 {
		t.Fatalf("empty hits=%v", got)
	}
}

func TestSearchSessionContentUsesOnlyTextBlocks(t *testing.T) {
	dir := t.TempDir()
	data := `{"type":"session","id":"one","timestamp":"x","cwd":"/tmp"}` + "\n" +
		`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"alpha"},{"type":"thinking","text":"secret"},{"type":"text","text":""},{"type":"text","text":"beta"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "one.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if got := searchSessionContent(dir, "secret"); len(got) != 0 {
		t.Fatalf("non-text block matched: %v", got)
	}
	if got := searchSessionContent(dir, "alpha  beta"); len(got) != 1 || got[0] != "one" {
		t.Fatalf("joined text blocks: %v", got)
	}
}
