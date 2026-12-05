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
