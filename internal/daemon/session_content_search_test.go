package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSearchSessionContent(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for id, line := range map[string]string{
		"one":  `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"alpha"},{"type":"thinking","text":"secret"},{"type":"text","text":""},{"type":"text","text":"beta"}]}}`,
		"tool": `{"type":"message","message":{"role":"toolResult","content":"alpha  beta"}}`,
	} {
		if err := store.Create(ctx, id, `{"type":"session","id":"`+id+`","cwd":"/tmp"}`); err != nil {
			t.Fatal(err)
		}
		if err := store.Append(ctx, id, line); err != nil {
			t.Fatal(err)
		}
	}
	if got := searchSessionContent(home, " ALPHA  BETA "); len(got) != 1 || got[0] != "one" {
		t.Fatalf("hits=%v", got)
	}
	if got := searchSessionContent(home, "secret"); len(got) != 0 {
		t.Fatalf("thinking matched: %v", got)
	}
	if got := searchSessionContent(home, " "); len(got) != 0 {
		t.Fatalf("empty hits=%v", got)
	}
}
