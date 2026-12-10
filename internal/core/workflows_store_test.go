package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestWorkflowImportAndGroup(t *testing.T) {
	home := t.TempDir()
	workflowDir := filepath.Join(home, "workflows")
	groupDir := filepath.Join(home, "agents-view-groups")
	for _, dir := range []string{workflowDir, groupDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data := `{"version":1,"model":"test/model","prompt":"hello","inputFields":{},"outputFields":{}}`
	for name, value := range map[string]string{filepath.Join(workflowDir, "example.json"): data, filepath.Join(workflowDir, ".installed.sha256"): "abc  example.json\n", filepath.Join(groupDir, "session-1"): "team"} {
		if err := os.WriteFile(name, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := importWorkflowFiles(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	w, err := LoadWorkflow(t.TempDir(), home, "example")
	if err != nil || w.Prompt != "hello" {
		t.Fatalf("workflow: %#v, %v", w, err)
	}
	label, err := ReadAgentViewGroup(home, "session-1")
	if err != nil || label != "team" {
		t.Fatalf("label: %q, %v", label, err)
	}
	var hash string
	if err := d.QueryRow(`SELECT installed_sha256 FROM workflows WHERE name='example'`).Scan(&hash); err != nil || hash != "abc" {
		t.Fatalf("hash: %q, %v", hash, err)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "workflows"), "workflows", "example.json")); err != nil {
		t.Fatal(err)
	}
}
