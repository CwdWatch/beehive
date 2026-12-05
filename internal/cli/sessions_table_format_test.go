package cli

import (
	"strings"
	"testing"
)

func TestFormatSessionsTableValuesUsesOperatorColumnsAndPrioritizesFailures(t *testing.T) {
	rows := []map[string]any{
		{"id": "idle", "activeSessionId": "a", "activity": "idle", "sessionName": "idle"},
		{"id": "failed", "activeSessionId": "a", "activity": "idle", "sessionName": "failed", "workerState": "failed"},
	}
	got := FormatSessionsTableValues(rows, 1_780_056_000_000)
	lines := strings.Split(got, "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "name") || !strings.HasPrefix(lines[1], "failed") || !strings.Contains(lines[0], "last heard") {
		t.Fatalf("unexpected sessions table: %q", got)
	}
	if !strings.Contains(lines[1], "worker failed") {
		t.Fatalf("missing failure detail: %q", got)
	}
}
