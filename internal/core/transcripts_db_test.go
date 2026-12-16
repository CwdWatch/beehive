package core

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestTranscriptsAppendTailReplace(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tr := OpenTranscripts(d)
	if err := tr.Create(ctx, "s1", `{"type":"session","id":"s1","timestamp":"t0"}`); err != nil {
		t.Fatal(err)
	}
	a, b, c := `{"type":"message","id":"a","timestamp":"t1"}`, `{"type":"message","id":"b","timestamp":"t2"}`, `{"type":"label","id":"c","timestamp":"t3"}`
	if err := tr.Append(ctx, "s1", a, b); err != nil {
		t.Fatal(err)
	}
	if err := tr.Append(ctx, "s1", c); err != nil {
		t.Fatal(err)
	}
	lines, last, err := tr.Lines(ctx, "s1", 1)
	if err != nil || last != 3 || !reflect.DeepEqual(lines, []string{b, c}) {
		t.Fatalf("Lines = %v %d %v", lines, last, err)
	}
	tail, first, err := tr.Tail(ctx, "s1", 2)
	if err != nil || first != 2 || !reflect.DeepEqual(tail, []string{b, c}) {
		t.Fatalf("Tail = %v %d %v", tail, first, err)
	}
	if err := tr.Replace(ctx, "s1", `{"type":"session","id":"s1","timestamp":"t0"}`, []string{c}); err != nil {
		t.Fatal(err)
	}
	rows, err := tr.List(ctx, nil)
	if err != nil || len(rows) != 1 || rows[0].Entries != 1 || rows[0].UpdatedAt != "t3" {
		t.Fatalf("List = %+v %v", rows, err)
	}
}

func TestTranscriptsSavedRootIDsIncludesForks(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tr := OpenTranscripts(d)
	for id, header := range map[string]string{
		"root":     `{"type":"session","id":"root","timestamp":"t0"}`,
		"fork":     `{"type":"session","id":"fork","timestamp":"t1","parentSession":"root","rlmDepth":0}`,
		"child":    `{"type":"session","id":"child","parentSession":"root","rlmDepth":1}`,
		"legacy":   `{"type":"session","id":"legacy","parentSession":"root"}`,
		"artifact": `{"type":"session","id":"artifact","parentSession":"root","rlmDepth":0}`,
	} {
		if err := tr.Create(ctx, id, header); err != nil {
			t.Fatal(err)
		}
	}
	if err := tr.RegisterSessionDir(ctx, "artifact", filepath.Join(dir, "session-artifacts", "root")); err != nil {
		t.Fatal(err)
	}
	ids, err := tr.SavedRootIDs(ctx)
	if err != nil || !reflect.DeepEqual(ids, []string{"fork", "root"}) {
		t.Fatalf("SavedRootIDs = %v, %v", ids, err)
	}
}

func TestTranscriptsNormalizeLegacyParentPath(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tr := OpenTranscripts(d)
	if err := tr.Create(ctx, "child", `{"type":"session","id":"child","parentSession":"/home/x/.beehive/sessions/parent.jsonl"}`); err != nil {
		t.Fatal(err)
	}
	parent := "parent"
	rows, err := tr.List(ctx, &parent)
	if err != nil || len(rows) != 1 || rows[0].ID != "child" {
		t.Fatalf("children of parent = %+v, %v", rows, err)
	}
}
