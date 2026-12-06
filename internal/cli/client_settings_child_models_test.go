package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChildModelChoicesUsesSearchableCatalog(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(session, []byte(`{"type":"session","id":"test","cwd":"/","timestamp":"now","rlmDepth":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_TEST_EMPTY_KEY", "")
	config := `{"providers":{"fixture-ready":{"baseUrl":"http://localhost:9","api":"openai-completions","apiKey":"test-key","models":[{"id":"one","name":"One","contextWindow":1000,"maxTokens":100}]},"fixture-unconfigured":{"baseUrl":"http://localhost:9","api":"openai-completions","apiKey":"BEEHIVE_TEST_EMPTY_KEY","models":[{"id":"two","name":"Two","contextWindow":1000,"maxTokens":100}]}}}`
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
	if !found["fixture-ready/one"] || found["fixture-unconfigured/two"] {
		t.Fatalf("ready=%v, unconfigured=%v", found["fixture-ready/one"], found["fixture-unconfigured/two"])
	}
}

func TestChildModelChoicesIgnoresMalformedCatalog(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(session, []byte(`{"type":"session","id":"test","cwd":"/","timestamp":"now","rlmDepth":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCliClientSettings(dir, dir).ChildModelChoices(session); err != nil {
		t.Fatal(err)
	}
}
