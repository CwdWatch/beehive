package types

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestCapturedSessionJSONLRoundTrips(t *testing.T) {
	f, e := os.Open("../../crates/bh-types/tests/data/captured-shapes.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	count := 0
	for s.Scan() {
		line := bytes.TrimSpace(s.Bytes())
		var entry FileEntry
		if e := json.Unmarshal(line, &entry); e != nil {
			t.Fatalf("line %d decode: %v", count+1, e)
		}
		got, e := json.Marshal(entry)
		if e != nil {
			t.Fatalf("line %d encode: %v", count+1, e)
		}
		var a, b any
		if json.Unmarshal(line, &a) != nil || json.Unmarshal(got, &b) != nil {
			t.Fatalf("line %d invalid JSON", count+1)
		}
		aj, _ := json.Marshal(a)
		bj, _ := json.Marshal(b)
		if !bytes.Equal(aj, bj) {
			t.Fatalf("line %d roundtrip mismatch", count+1)
		}
		count++
	}
	if e := s.Err(); e != nil {
		t.Fatal(e)
	}
	if count == 0 {
		t.Fatal("fixture had no lines")
	}
}
func TestAgentMessageTaggedRoundTrip(t *testing.T) {
	line := []byte(`{"role":"custom","customType":"notice","content":"hello","display":true,"timestamp":7,"future":{"x":1}}`)
	var m AgentMessage
	if e := json.Unmarshal(line, &m); e != nil {
		t.Fatal(e)
	}
	got, e := json.Marshal(m)
	if e != nil || !bytes.Equal(got, line) {
		t.Fatalf("%s %v", got, e)
	}
}

func TestCustomMessageMissingClockFillsAndSerializes(t *testing.T) {
	var m AgentMessage
	if e := json.Unmarshal([]byte(`{"role":"custom","customType":"heartbeat_prompt","content":"nudge","display":true}`), &m); e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	if e := json.Unmarshal(m.Raw, &v); e != nil {
		t.Fatal(e)
	}
	if ts, ok := v["timestamp"].(float64); !ok || ts <= 0 {
		t.Fatalf("timestamp missing: %s", m.Raw)
	}
}
