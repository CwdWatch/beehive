package core

import "testing"

func TestSessionTelemetryNoteSkillUsed(t *testing.T) {
	telemetry := &SessionTelemetry{}
	telemetry.NoteSkillUsed()
	telemetry.NoteSkillUsed()
	if got := telemetry.State["skill_use_count"]; got != uint64(2) {
		t.Fatalf("skill use count = %#v, want 2", got)
	}
}
