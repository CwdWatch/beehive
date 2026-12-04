package cli

import (
	"os"
	"path/filepath"
	"testing"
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
	if FormatIncidentTime(ms) != "2026-12-04T20:02:00.000Z" {
		t.Fatal(FormatIncidentTime(ms))
	}
	if _, e = ParseIncidentTimeBound("2026-02-30", "0", "--since"); e == nil {
		t.Fatal("accepted impossible date")
	}
}
