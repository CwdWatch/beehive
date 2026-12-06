package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSessionDiscoveryReadsOnlyTheFirstJSONLLine(t *testing.T) {
	dir := t.TempDir()
	cwd, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	fields := `"type":"session","version":3,"id":"saved","timestamp":"2026-01-01T00:00:00Z","cwd":` + string(cwd)
	for name, data := range map[string]string{
		"saved.jsonl":        "{" + fields + "}",
		"split.jsonl":        "{\n" + fields + "}\n",
		"blank.jsonl":        "\n{" + fields + "}\n",
		"junk.jsonl":         "{" + fields + "} junk\n",
		"missing.jsonl":      `{"id":"saved","cwd":` + string(cwd) + `}`,
		"invalid-id.jsonl":   `{"id":"../saved","timestamp":"t","cwd":` + string(cwd) + `}`,
		"invalid-utf8.jsonl": "{" + fields + ",\"extra\":\"\xff\"}",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := []SessionHeaderInfo{{Path: filepath.Join(dir, "saved.jsonl"), ID: "saved", CWD: dir}}
	if got := ScanSessionHeaders(dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("discovered %+v, want %+v", got, want)
	}
}
