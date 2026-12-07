package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestModelTablePadsUnicodeByCharacterCount(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	printModelTable([]types.Model{{Provider: "界", ID: "e\u0301"}})
	os.Stdout = old
	w.Close()
	got, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := "provider  model  context  max-out  thinking  images\n" +
		"界         e\u0301     0        0        no        no    \n"
	if string(got) != want {
		t.Fatalf("table = %q, want %q", got, want)
	}
}

func TestTokenCountMatchesModelCatalogFormatting(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want string
	}{{0, "0"}, {100, "100"}, {128000, "128K"}, {163840, "163.8K"}, {1000000, "1M"}, {1310720, "1.3M"}} {
		if got := tokenCount(tc.n); got != tc.want {
			t.Errorf("tokenCount(%d)=%q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestFuzzyModelsMatchesSwappedDigitLetterGroups(t *testing.T) {
	models := []types.Model{{Provider: "test", ID: "1m-model"}, {Provider: "test", ID: "other"}}
	got := fuzzyModels(models, "m1")
	if len(got) != 1 || got[0].ID != "1m-model" {
		t.Fatalf("fuzzy result = %#v", got)
	}
}

func TestFuzzyModelsUsesProviderAndIDWithBestMatchFirst(t *testing.T) {
	models := []types.Model{{Provider: "openai", ID: "gpt-4o"}, {Provider: "anthropic", ID: "claude-sonnet"}, {Provider: "openai", ID: "gpt-4.1"}}
	got := fuzzyModels(models, "gpt 41")
	if len(got) != 1 || got[0].ID != "gpt-4.1" {
		t.Fatalf("fuzzy result = %#v", got)
	}
	got = fuzzyModels(models, "openai")
	if len(got) != 2 || got[0].Provider != "openai" {
		t.Fatalf("provider fuzzy result = %#v", got)
	}
}

func TestListModelsNoMatchPreservesSearchText(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	models := `{"providers":{"synthetic":{"baseUrl":"http://localhost/v1","apiKey":"fake","api":"openai-completions","models":[{"id":"testmodel"}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	code := RunListModels(`absent"query`)
	os.Stdout = old
	w.Close()
	got, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if want := "No models matching \"absent\"query\"\n"; code != 0 || string(got) != want {
		t.Fatalf("code=%d output=%q, want 0 and %q", code, got, want)
	}
}
