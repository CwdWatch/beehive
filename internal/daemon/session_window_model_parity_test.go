package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowedSessionModelUsesExactMessageRole(t *testing.T) {
	body := `{"type":"session","id":"s","version":3,"cwd":"/work","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"type":"model_change","id":"a","parentId":null,"timestamp":"t","provider":"old","modelId":"old-model"}` + "\n" +
		`{"type":"message","id":"b","parentId":"a","timestamp":"t","message":{"role":"assistant","Role":"user","api":"openai-completions","provider":"new","model":"new-model","content":[],"usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":0}}` + "\n"
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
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
