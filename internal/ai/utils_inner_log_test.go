package ai

import (
	"strings"
	"testing"
)

func TestLoggerEmitsStructuredEntry(t *testing.T) {
	var got LogEntry
	SetLogSink(func(entry LogEntry) { got = entry })
	defer SetLogSink(nil)
	GetLogger("unit").Error("boom", map[string]any{"request": 3})
	if got.Level != LogError || got.Component != "unit" || got.Msg != "boom" || got.Fields["request"] != 3 {
		t.Fatalf("entry=%+v", got)
	}
	if len(got.Ts) != 24 || !strings.HasSuffix(got.Ts, "Z") {
		t.Fatalf("timestamp=%q", got.Ts)
	}
}
