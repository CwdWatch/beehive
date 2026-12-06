package types

import (
	"encoding/json"
	"testing"
)

func TestCompactionRecordRustCodec(t *testing.T) {
	cases := []struct {
		input, want string
		unknown     bool
	}{
		{`{"type":"compaction","summary":"s","firstKeptEntryId":"x","tokensBefore":4,"details":null,"fromHook":null,"remote":null}`, `{"type":"compaction","summary":"s","firstKeptEntryId":"x","tokensBefore":4,"id":null,"parentId":null,"timestamp":null}`, false},
		{`{"type":"compaction","summary":"s","firstKeptEntryId":"x","tokensBefore":4,"fromHook":"bad"}`, `{"type":"compaction","summary":"s","firstKeptEntryId":"x","tokensBefore":4,"fromHook":"bad"}`, true},
	}
	for _, tc := range cases {
		var entry FileEntry
		if err := json.Unmarshal([]byte(tc.input), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Unknown != tc.unknown {
			t.Errorf("%s: unknown = %v", tc.input, entry.Unknown)
		}
		got, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("got %s; want %s", got, tc.want)
		}
	}
}
