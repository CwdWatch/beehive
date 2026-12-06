package daemon

import (
	"testing"
	"time"
)

func TestInjectedPromptTimestamp(t *testing.T) {
	for _, tc := range []struct {
		name, timestamp string
		want            uint64
		invalid         bool
	}{
		{name: "missing"}, {name: "zero", timestamp: `,"timestamp":0`}, {name: "explicit", timestamp: `,"timestamp":42`, want: 42}, {name: "null", timestamp: `,"timestamp":null`, invalid: true},
		{name: "negative", timestamp: `,"timestamp":-1`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := uint64(time.Now().UnixMilli())
			row := []byte(`{"customType":"fixture","content":"hello","display":true` + tc.timestamp + `}`)
			got, err := decodeInjectedPromptMessage(row)
			after := uint64(time.Now().UnixMilli())
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid timestamp accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "missing" {
				if got.Timestamp < before || got.Timestamp > after {
					t.Fatalf("timestamp %d outside [%d,%d]", got.Timestamp, before, after)
				}
			} else if got.Timestamp != tc.want {
				t.Fatalf("timestamp %d, want %d", got.Timestamp, tc.want)
			}
		})
	}
}
