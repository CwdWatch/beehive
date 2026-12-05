package daemon

import "testing"

func TestNoteWorkerGenerationPreservesSameGenerationWatermark(t *testing.T) {
	roster := NewAgentRoster()
	roster.NoteWorkerGeneration("worker", "instance-1")
	if !roster.AcceptDeltaSequence("worker", "instance-1", 7) {
		t.Fatal("initial sequence rejected")
	}
	roster.NoteWorkerGeneration("worker", "instance-1")
	if roster.AcceptDeltaSequence("worker", "instance-1", 7) {
		t.Fatal("same-generation re-registration reset the watermark")
	}
	roster.NoteWorkerGeneration("worker", "instance-2")
	if !roster.AcceptDeltaSequence("worker", "instance-2", 1) {
		t.Fatal("replacement generation did not reset the watermark")
	}
}
