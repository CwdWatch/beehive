package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFormatSessionsTableValuesRoundsUsageLikeRust(t *testing.T) {
	rows := []map[string]any{{"id": "s", "usage": map[string]any{"inputTokens": uint64(1250), "cost": 1.125}}}
	got := FormatSessionsTableValues(rows, 0)
	if !strings.Contains(got, "1.3k/0 $1.13") {
		t.Fatalf("unexpected usage: %q", got)
	}
}

func TestFormatSessionsTableValuesAbsentAndNullUsage(t *testing.T) {
	rows := []map[string]any{{"id": "absent"}, {"id": "null", "usage": nil}, {"id": "zero", "usage": map[string]any{}}}
	got := FormatSessionsTableValues(rows, 0)
	lines := strings.Split(got, "\n")
	if len(lines) != 4 || strings.Contains(lines[1], "0/0 $0.00") || !strings.Contains(lines[2], "0/0 $0.00") || !strings.Contains(lines[3], "0/0 $0.00") {
		t.Fatalf("unexpected usage cells: %q", got)
	}
}

func TestFormatSessionsTableValuesJSONTokenNumbers(t *testing.T) {
	decoder := json.NewDecoder(strings.NewReader(`[{"id":"s","usage":{"inputTokens":1.5,"outputTokens":1.0,"cost":1.25}},{"id":"large","usage":{"inputTokens":9007199254740993,"outputTokens":18446744073709551616}}]`))
	decoder.UseNumber()
	var rows []map[string]any
	if err := decoder.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	got := FormatSessionsTableValues(rows, 0)
	if !strings.Contains(got, "0/0 $1.25") || !strings.Contains(got, "9007199.3b/0 $0.00") {
		t.Fatalf("unexpected usage: %q", got)
	}
	usage := rows[1]["usage"].(map[string]any)
	if n := numberValue(usage["inputTokens"]); n != 9007199254740993 {
		t.Fatalf("integer lost precision: %d", n)
	}
}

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
