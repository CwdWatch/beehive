package daemon

import (
	"context"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"path/filepath"
	"testing"
)

func TestWindowedSessionModelUsesExactMessageRole(t *testing.T) {
	body := `{"type":"session","id":"s","version":3,"cwd":"/work","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"type":"model_change","id":"a","parentId":null,"timestamp":"t","provider":"old","modelId":"old-model"}` + "\n" +
		`{"type":"message","id":"b","parentId":"a","timestamp":"t","message":{"role":"assistant","Role":"user","api":"openai-completions","provider":"new","model":"new-model","content":[],"usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":0}}` + "\n"
	path := filepath.Join(t.TempDir(), "session.jsonl")
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if err := transcripts.Create(context.Background(), "session", lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), "session", lines[1:]...); err != nil {
		t.Fatal(err)
	}
	want := [2]string{"new", "new-model"}
	info, ok := ReadSessionInfo(path)
	if !ok || info.Model == nil || *info.Model != want {
		t.Fatalf("listing model = %v, ok = %v", info.Model, ok)
	}
	full, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := full.RestoredSettings().Model; got == nil || *got != want {
		t.Fatalf("full model = %v", got)
	}
	for _, phase := range []string{"cold", "warm"} {
		window, err := OpenSessionFileWindowed(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := window.RestoredSettings().Model; got == nil || *got != want {
			t.Errorf("%s window model = %v, want %v", phase, got, want)
		}
	}
}
