package types

import (
	"encoding/json"
	"testing"
)

func TestCustomEntryCanonicalizesValueNumbers(t *testing.T) {
	input := `{"type":"custom","customType":"note","data":{"a":[1e+02,-0.0]},"id":"e1","extra":{"n":2.50},"parentId":null}`
	var entry FileEntry
	if err := json.Unmarshal([]byte(input), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Unknown {
		t.Fatal("valid custom row treated as unknown")
	}
	got, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"custom","customType":"note","data":{"a":[100.0,-0.0]},"id":"e1","extra":{"n":2.5},"parentId":null,"id":"e1","parentId":null,"timestamp":null}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestCustomEntryRejectsOutOfRangeNumbers(t *testing.T) {
	for _, input := range []string{
		`{"type":"custom","customType":"note","data":{"n":1e400}}`,
		`{"type":"custom","customType":"note","data":{"n":1e400,"n":1}}`,
	} {
		var entry FileEntry
		if err := json.Unmarshal([]byte(input), &entry); err == nil {
			t.Errorf("accepted out-of-range JSON number: %s", input)
		}
	}
}
