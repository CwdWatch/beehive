package cli

import (
	"context"

	"github.com/csmoke66/beehive/internal/core"
	"os"
	"path/filepath"
	"testing"
)

func TestChildModelChoicesUsesSearchableCatalog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	session := "test"
	store, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), session, `{"type":"session","id":"test","cwd":"/","timestamp":"now","rlmDepth":0}`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_TEST_EMPTY_KEY", "")
	config := `{"providers":{"openai":{"baseUrl":"http://localhost:9","api":"openai-completions","apiKey":"test-key","models":[{"id":"one","name":"One","contextWindow":1000,"maxTokens":100}]},"deepseek":{"baseUrl":"http://localhost:9","api":"openai-completions","apiKey":"BEEHIVE_TEST_EMPTY_KEY","models":[{"id":"two","name":"Two","contextWindow":1000,"maxTokens":100}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	choices, err := NewCliClientSettings(dir, dir).ChildModelChoices(session)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, choice := range choices.Models {
		found[choice.Selector] = true
	}
	if !found["openai/one"] || found["deepseek/two"] {
		t.Fatalf("ready=%v, unconfigured=%v", found["openai/one"], found["deepseek/two"])
	}
}

func TestChildModelChoicesIgnoresMalformedCatalog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	session := "test"
	store, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), session, `{"type":"session","id":"test","cwd":"/","timestamp":"now","rlmDepth":0}`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCliClientSettings(dir, dir).ChildModelChoices(session); err != nil {
		t.Fatal(err)
	}
}
