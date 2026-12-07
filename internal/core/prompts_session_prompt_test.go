package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPromptAddCannotReusePersistedSegmentName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prompt-segments.json")
	const saved = `{"defaults":{"retired":null},"added":{"empty":""}}`
	if err := os.WriteFile(path, []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	prompt, err := OpenSessionPrompt(SystemPromptBreakdown{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"retired", "empty"} {
		if err := prompt.Edit(PromptSegmentEdit{Kind: "add", Name: name, Body: "new"}); err == nil {
			t.Errorf("allowed duplicate name %s", name)
		}
	}
	contents, err := os.ReadFile(path)
	if err != nil || string(contents) != saved {
		t.Fatalf("saved edits changed: %s, %v", contents, err)
	}
}

func TestPromptEditWritesSerdeCompatibleJSON(t *testing.T) {
	dir := t.TempDir()
	prompt, err := OpenSessionPrompt(SystemPromptBreakdown{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := prompt.Edit(PromptSegmentEdit{Kind: "add", Name: "guidance", Body: "A < B & C > D\nSecond line.\u2028"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "prompt-segments.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"defaults\": {},\n  \"added\": {\n    \"guidance\": \"A < B & C > D\\nSecond line.\u2028\"\n  }\n}"
	if string(got) != want {
		t.Fatalf("prompt segments: got %q, want %q", got, want)
	}
}
