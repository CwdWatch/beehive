package types

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestCapturedSessionJSONLRoundTrips(t *testing.T) {
	f, e := os.Open("testdata/captured-shapes.jsonl")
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

func TestSessionEntryTaggedFlattenOrder(t *testing.T) {
	in := []byte(`{"timestamp":"2026-01-01T00:00:00Z","parentId":null,"id":"e1","message":{"timestamp":7,"content":"hi","role":"user"},"type":"message","future":1}`)
	var f FileEntry
	if e := json.Unmarshal(in, &f); e != nil {
		t.Fatal(e)
	}
	got, e := json.Marshal(f)
	if e != nil {
		t.Fatal(e)
	}
	want := `{"type":"message","message":{"role":"user","content":"hi","timestamp":7},"id":"e1","parentId":null,"timestamp":"2026-01-01T00:00:00Z","future":1}`
	if string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
}
func TestUnknownSessionEntryPreservesVerbatimOrder(t *testing.T) {
	in := []byte(`{"future":1,"type":"future_entry","id":"e1"}`)
	var f FileEntry
	if e := json.Unmarshal(in, &f); e != nil {
		t.Fatal(e)
	}
	if !f.Unknown {
		t.Fatal("unknown tag treated as known")
	}
	got, e := json.Marshal(f)
	if e != nil || string(got) != string(in) {
		t.Fatalf("%s %v", got, e)
	}
}

func TestCustomRecordValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   string
		unknown bool
	}{
		{"invalid content", `{"type":"custom_message","customType":"x","content":{},"display":true}`, true},
		{"raw content blocks", `{"type":"custom_message","customType":"x","content":[42,null],"display":true}`, false},
		{"invalid text block", `{"type":"custom_message","customType":"x","content":[{"type":"text"}],"display":true}`, true},
		{"custom message invalid content", `{"type":"message","message":{"role":"custom","customType":"x","content":{},"display":true,"timestamp":1}}`, true},
		{"custom message negative timestamp", `{"type":"message","message":{"role":"custom","customType":"x","content":"ok","display":true,"timestamp":-1}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var entry FileEntry
			if err := json.Unmarshal([]byte(tc.input), &entry); err != nil {
				t.Fatal(err)
			}
			if entry.Unknown != tc.unknown {
				t.Fatalf("Unknown = %v, want %v", entry.Unknown, tc.unknown)
			}
		})
	}
}

func TestCustomEntryNullableFields(t *testing.T) {
	var entry CustomEntry
	if err := json.Unmarshal([]byte(`{"customType":null}`), &entry); err == nil {
		t.Fatal("null customType accepted")
	}
	if err := json.Unmarshal([]byte(`{"customType":"x","data":null}`), &entry); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(entry)
	if err != nil || string(got) != `{"customType":"x"}` {
		t.Fatalf("got %s, err %v", got, err)
	}
}

// Based on the user-message record in Rust's captured-shapes.jsonl (c9).
func TestCapturedUserMessageRejectsInvalidContentAndTimestamp(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		unknown       bool
	}{
		{"captured", `{"role":"user","content":[{"type":"text","text":"see"},{"type":"image","data":"QQ==","mimeType":"image/png"}],"timestamp":1}`, false},
		{"object content", `{"role":"user","content":{},"timestamp":1}`, true},
		{"negative timestamp", `{"role":"user","content":"see","timestamp":-1}`, true},
		{"fractional timestamp", `{"role":"user","content":"see","timestamp":1.5}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var entry FileEntry
			input := `{"type":"message","id":"c9","parentId":"p1","timestamp":"2026-01-01T00:00:00.000Z","message":` + tc.message + `}`
			if err := json.Unmarshal([]byte(input), &entry); err != nil {
				t.Fatal(err)
			}
			if entry.Unknown != tc.unknown {
				t.Fatalf("Unknown = %v, want %v", entry.Unknown, tc.unknown)
			}
		})
	}
}

func TestSessionInfoOptionalFieldsCanonicalize(t *testing.T) {
	var entry FileEntry
	if err := json.Unmarshal([]byte(`{"type":"session_info","name":null}`), &entry); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"session_info","id":null,"parentId":null,"timestamp":null}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestCustomEntryInvalidBaseStaysUnknown(t *testing.T) {
	input := `{"type":"custom","customType":"note","id":42,"extra":1e+02}`
	var entry FileEntry
	if err := json.Unmarshal([]byte(input), &entry); err != nil {
		t.Fatal(err)
	}
	if !entry.Unknown {
		t.Fatal("invalid base was accepted")
	}
	got, err := json.Marshal(entry)
	if err != nil || string(got) != input {
		t.Fatalf("got %s, err %v", got, err)
	}
}

func TestCustomEntryFlattenedRestRewrite(t *testing.T) {
	input := `{"type":"custom","id":"e1","extra":{"x":1},"parentId":null,"timestamp":"t","customType":"note","data":null}`
	var entry FileEntry
	if err := json.Unmarshal([]byte(input), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Unknown || entry.ID != "e1" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	got, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"custom","customType":"note","id":"e1","extra":{"x":1},"parentId":null,"timestamp":"t","id":"e1","parentId":null,"timestamp":"t"}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
