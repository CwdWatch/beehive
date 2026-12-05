package daemon

import (
	"encoding/json"
	"testing"
)

func TestInterruptedCompactionDisclosureFromPayload(t *testing.T) {
	got, err := InterruptedCompactionDisclosureFromPayload(json.RawMessage(`{"interruptedCompaction":{"reason":"threshold","declaredAt":"2026-09-23T06:00:00Z"}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"customType": "compaction_outcome", "content": "Compaction cancelled", "display": true, "details": map[string]any{"reason": "threshold", "outcome": "cancelled"}}
	if got == nil || got.DeclaredAt != "2026-09-23T06:00:00Z" {
		t.Fatalf("got %#v", got)
	}
	actual, _ := json.Marshal(got.Row)
	expected, _ := json.Marshal(want)
	if string(actual) != string(expected) {
		t.Fatalf("row %s; want %s", actual, expected)
	}
	for _, payload := range []string{`{}`, `{"interruptedCompaction":{"reason":"manual"}}`, `{"interruptedCompaction":{"reason":"other"}}`} {
		got, err := InterruptedCompactionDisclosureFromPayload(json.RawMessage(payload))
		if err != nil || got != nil {
			t.Fatalf("payload %s: got %#v err %v", payload, got, err)
		}
	}
}

func TestCompactionResultValueOmitsNonWireResultFields(t *testing.T) {
	got, err := CompactionResultValue(json.RawMessage(`{"summary":"s","firstKeptEntryId":"id","tokensBefore":42,"usage":{"input":3},"details":{"stale":true}}`), json.RawMessage(`{"details":{"readFiles":["a"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"firstKeptEntryId":"id","summary":"s","tokensBefore":42,"details":{"readFiles":["a"]}}` {
		t.Fatalf("result %s", got)
	}
}

func TestCompactionEndEventMapsManualOutcomes(t *testing.T) {
	instructions := "shorter"
	cases := []struct {
		name    string
		outcome CompactionOutcome
		want    map[string]any
	}{
		{
			name: "success",
			outcome: CompactionOutcome{Kind: "compacted", Run: &CompactionRun{
				Result: json.RawMessage(`{"summary":"s","firstKeptEntryId":"id","tokensBefore":42}`),
				Entry:  json.RawMessage(`{"details":{"readFiles":["a"]}}`),
			}},
			want: map[string]any{"type": "compaction_end", "reason": "manual", "result": json.RawMessage(`{"firstKeptEntryId":"id","summary":"s","tokensBefore":42,"details":{"readFiles":["a"]}}`), "aborted": false, "willRetry": false, "customInstructions": "shorter"},
		},
		{name: "skipped", outcome: CompactionOutcome{Kind: "skipped", Message: "busy"}, want: map[string]any{"type": "compaction_end", "reason": "manual", "aborted": false, "willRetry": false, "errorMessage": "busy", "errorSeverity": "warning", "customInstructions": "shorter"}},
		{name: "failed", outcome: CompactionOutcome{Kind: "failed", Error: "provider failed"}, want: map[string]any{"type": "compaction_end", "reason": "manual", "aborted": false, "willRetry": false, "errorMessage": "Compaction failed: provider failed", "errorSeverity": "error", "customInstructions": "shorter"}},
		{name: "aborted", outcome: CompactionOutcome{Kind: "aborted"}, want: map[string]any{"type": "compaction_end", "reason": "manual", "aborted": true, "willRetry": false, "errorSeverity": "error", "customInstructions": "shorter"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CompactionEndEvent(tc.outcome, &instructions)
			if err != nil {
				t.Fatal(err)
			}
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(tc.want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("event %s; want %s", gotJSON, wantJSON)
			}
		})
	}
	if _, err := CompactionEndEvent(CompactionOutcome{Kind: "compacted"}, nil); err == nil {
		t.Fatal("success without result must fail")
	}
}
