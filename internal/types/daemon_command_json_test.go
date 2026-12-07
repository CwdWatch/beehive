package types

import (
	"encoding/json"
	"testing"
)

func TestPromptSegmentWireTypes(t *testing.T) {
	var seg SessionPromptSegment
	if err := json.Unmarshal([]byte(`{"name":"x","body":"body","state":"modified"}`), &seg); err != nil {
		t.Fatal(err)
	}
	if seg.Name != "x" || seg.State != PromptSegmentStateModified {
		t.Fatalf("segment=%+v", seg)
	}
	var edit PromptSegmentEdit
	if err := json.Unmarshal([]byte(`{"op":"replace","name":"x","body":"next"}`), &edit); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(edit)
	// Rust's internally tagged enum writes the tag before its named fields.
	if err != nil || string(encoded) != `{"op":"replace","name":"x","body":"next"}` {
		t.Fatalf("encoded=%s err=%v", encoded, err)
	}
}

func TestTranscriptPageWireAndHistoryRule(t *testing.T) {
	for _, tc := range []struct {
		input string
		reads bool
	}{{`{"from":"end","limit":5}`, false}, {`{"from":"end","before":"e","limit":5}`, true}, {`{"from":"start","limit":5}`, true}} {
		var page TranscriptPage
		if err := json.Unmarshal([]byte(tc.input), &page); err != nil {
			t.Fatal(err)
		}
		if page.ReadsHistory() != tc.reads {
			t.Errorf("page %s ReadsHistory=%v", tc.input, page.ReadsHistory())
		}
		if _, err := json.Marshal(page); err != nil {
			t.Fatal(err)
		}
	}
	var invalid TranscriptPage
	if err := json.Unmarshal([]byte(`{"from":"future","limit":1}`), &invalid); err == nil {
		t.Fatal("accepted unknown transcript page variant")
	}
}

func TestDaemonCommandEnumsRejectUnknownValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target any
		raw    string
	}{
		{"streaming behavior", new(StreamingBehavior), `"queue"`},
		{"session lifecycle", new(DaemonSessionLifecycle), `"temporary"`},
		{"cycle direction", new(CycleDirection), `"sideways"`},
		{"fork position", new(ForkPosition), `"after"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.raw), tc.target); err == nil {
				t.Fatalf("accepted %s", tc.raw)
			}
		})
	}
}

func TestDaemonCommandValidatesTypedFields(t *testing.T) {
	for _, raw := range []string{
		`{"type":"abort","activeSessionId":42}`,
		`{"type":"list","cwd":false}`,
		`{"type":"get_session_messages","activeSessionId":"s","start":0,"limit":-1,"roles":[]}`,
		`{"type":"get_session_messages","activeSessionId":"s","start":0,"limit":1,"roles":[null]}`,
		`{"type":"create","env":{"HERDR_ENV":null}}`,
		`{"type":"prompt","activeSessionId":"s","message":"hello","queueIfBusy":"yes"}`,
		`{"type":"prompt","activeSessionId":"s","message":"hello","streamingBehavior":"queue"}`,
	} {
		var command DaemonCommand
		if err := json.Unmarshal([]byte(raw), &command); err == nil {
			t.Fatalf("accepted command with invalid field types: %s", raw)
		}
	}
	var command DaemonCommand
	if err := json.Unmarshal([]byte(`{"type":"prompt","activeSessionId":"s","message":"hello","input":{"queueIfBusy":"yes"}}`), &command); err != nil {
		t.Fatalf("rejected unknown flattened field: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"type":"append_custom_message","activeSessionId":"s","message":null}`), &command); err != nil {
		t.Fatalf("rejected null JSON value field: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"type":"list","all":null,"cwd":null}`), &command); err != nil {
		t.Fatalf("rejected nullable optional fields: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"type":"abort","activeSessionId":"s","futureField":{"x":1}}`), &command); err != nil {
		t.Fatalf("rejected command with unknown flattened field: %v", err)
	}
}
