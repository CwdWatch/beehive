package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestInitialMessageOrderAndConsumption(t *testing.T) {
	messages := []string{"prompt", "later"}
	stdin, file := "pipe", "file"
	got := BuildInitialMessage(&messages, &file, &stdin)
	if got.InitialMessage == nil || *got.InitialMessage != "pipe\n\nfile\n\nprompt" {
		t.Fatalf("message: %#v", got)
	}
	if len(messages) != 1 || messages[0] != "later" {
		t.Fatalf("remaining: %v", messages)
	}
}
func TestPromptWordsDoNotBypassCwdValidation(t *testing.T) {
	t.Setenv(EnvAgentDir, t.TempDir())
	missing := filepath.Join(t.TempDir(), "missing")
	for _, word := range []string{"version", "models"} {
		t.Run(word, func(t *testing.T) {
			_, err := mainImplWithRuntime([]string{word, "--cwd", missing}, nil)
			if err == nil || !strings.HasPrefix(err.Error(), "Cannot use cwd "+missing+": ") {
				t.Fatalf("error = %v, want cwd validation error", err)
			}
		})
	}
}

func TestGlobalFlagCommandRotation(t *testing.T) {
	got := RotateGlobalFlagsBeforeCommand([]string{"--cwd", "/work", "sessions", "--json"}, map[string]bool{"sessions": true}, nil)
	want := []string{"sessions", "--json", "--cwd", "/work"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
}
func TestFileArgumentTextAndMissingError(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "note.md")
	if e := os.WriteFile(file, []byte("content"), 0600); e != nil {
		t.Fatal(e)
	}
	got, e := ProcessFileArguments([]string{"note.md"}, dir, true)
	if e != nil {
		t.Fatal(e)
	}
	if got.Text != "<file name=\""+file+"\">\ncontent\n</file>\n" {
		t.Fatalf("%q", got.Text)
	}
	_, e = ProcessFileArguments([]string{filepath.Join(dir, "missing")}, dir, true)
	if e == nil || e.Error() != "Error: File not found: "+filepath.Join(dir, "missing") {
		t.Fatalf("%v", e)
	}
}
func TestIncidentTimeUTCAndDateOnly(t *testing.T) {
	now := int64(1796342400000)
	ms, e := ParseIncidentTimeBound("20:02", now, "--since")
	if e != nil {
		t.Fatal(e)
	}
	if FormatIncidentTime(ms) != "12-04 20:02:00" {
		t.Fatal(FormatIncidentTime(ms))
	}
	if _, e = ParseIncidentTimeBound("2026-02-30", 0, "--since"); e == nil {
		t.Fatal("accepted impossible date")
	}
}

func TestPrintGoalQueueFramesAndLaneConsumption(t *testing.T) {
	var events []map[string]any
	surface := NewPrintGoalSurface(true, func(event map[string]any) { events = append(events, event) })
	row := types.CustomMessage{Content: types.UserContent{Text: "continue this"}}
	surface.queue(row, goalFollowUp)
	surface.budgetCrossed.Store(true)
	if got := surface.TakeBudgetSteer(); got != nil {
		t.Fatalf("budget lane consumed follow-up: %#v", got)
	}
	got := surface.TakeThresholdContinuation()
	if got == nil || types.UserContentText(got.Content) != "continue this" {
		t.Fatalf("follow-up: %#v", got)
	}
	if len(events) != 1 || events[0]["type"] != "session_action_update" {
		t.Fatalf("events: %#v", events)
	}
	actions := events[0]["actions"].(map[string]any)
	if actions["queuedCount"] != 1 || !reflect.DeepEqual(actions["followUps"], []string{"continue this"}) {
		t.Fatalf("actions: %#v", actions)
	}
}
func TestPrintGoalActionSnapshotDeduplicatesAndCompactsLabel(t *testing.T) {
	var events []map[string]any
	surface := NewPrintGoalSurface(true, func(event map[string]any) { events = append(events, event) })
	snapshot := map[string]any{"queuedCount": 0, "steering": []string{}, "followUps": []string{}}
	surface.action(snapshot)
	surface.action(snapshot)
	surface.actionPhase("preparing", compactGoalText(" one  two "+string(make([]byte, 0)), 160))
	if len(events) != 2 {
		t.Fatalf("want deduplicated idle + preparing frames, got %d", len(events))
	}
	if got := compactGoalText(" a\n b ", 160); got != "a b" {
		t.Fatalf("compaction: %q", got)
	}
	if got := compactGoalText("abcdefghijklmnopqrstuvwxyz", 10); got != "abcdefg..." {
		t.Fatalf("truncated label: %q", got)
	}
	if _, err := json.Marshal(events); err != nil {
		t.Fatal(err)
	}
}
