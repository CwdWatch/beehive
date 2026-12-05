package cli

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSkillsJSONIncludesStates(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	statuses := []SkillStatus{
		{Name: "one", Path: "/one", SkillState: core.SkillState{Kind: core.SkillActive}},
		{Name: "two", Path: "/two", SkillState: core.SkillState{Kind: core.SkillShadowed, WinnerPath: "/one"}},
	}
	load := func(_, _ string) ([]SkillStatus, error) { return statuses, nil }
	if code := RunSkillsCommand([]string{"--json"}, "", load, out, os.Stderr); code != 0 {
		t.Fatalf("exit: %d", code)
	}
	if _, err := out.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.NewDecoder(out).Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"skills": []any{
		map[string]any{"name": "one", "path": "/one", "state": "active"},
		map[string]any{"name": "two", "path": "/two", "state": "shadowed", "winnerPath": "/one"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
