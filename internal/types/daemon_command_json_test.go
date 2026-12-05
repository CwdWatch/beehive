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
	if err != nil || string(encoded) != `{"body":"next","name":"x","op":"replace"}` {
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
