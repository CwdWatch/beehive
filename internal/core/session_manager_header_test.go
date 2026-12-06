package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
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

func TestContinueFindsNewestSessionBeforeUnixEpoch(t *testing.T) {
	dir := t.TempDir()
	for i, id := range []string{"older", "newer"} {
		path := filepath.Join(dir, id+".jsonl")
		data, err := json.Marshal(map[string]string{"id": id, "timestamp": "1969-12-31T23:59:00Z", "cwd": dir})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		modified := time.Unix(-2+int64(i), 0)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	if got := FindMostRecentSessionForCWD(dir, dir); got == nil || *got != filepath.Join(dir, "newer.jsonl") {
		t.Fatalf("most recent session = %v, want newer.jsonl", got)
	}
}
