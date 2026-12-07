package types

import (
	"encoding/json"
	"testing"
)

func TestSessionHeaderValidationAndUnknownRoundTrip(t *testing.T) {
	in := []byte(`{"id":"session-1","timestamp":"t","cwd":"/tmp","future":{"x":1}}`)
	var header SessionHeader
	if err := json.Unmarshal(in, &header); err != nil {
		t.Fatal(err)
	}
	if header.ID != "session-1" || len(header.Rest.Keys) != 1 || header.Rest.Keys[0] != "future" {
		t.Fatalf("header=%+v", header)
	}
	out, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("round-trip fields=%v", got)
	}
	for _, id := range []string{"", ".", "..", "../outside", "a\\\\b", "a:b"} {
		var invalid SessionHeader
		if err = json.Unmarshal([]byte(`{"id":"`+id+`","timestamp":"t","cwd":"/tmp"}`), &invalid); err == nil {
			t.Errorf("accepted invalid session id %q", id)
		}
	}
}

func TestSessionHeaderReuseClearsOptionalFields(t *testing.T) {
	var header SessionHeader
	for _, input := range []string{
		`{"id":"first","timestamp":"t","cwd":"/","version":2,"parentSession":"p","rlmDepth":3,"git":{"branch":"main"},"old":1}`,
		`{"id":"second","timestamp":"u","cwd":"/new","z":{"n":1},"a":[true]}`,
	} {
		if err := json.Unmarshal([]byte(input), &header); err != nil {
			t.Fatal(err)
		}
	}
	got, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"second","timestamp":"u","cwd":"/new","z":{"n":1},"a":[true]}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestLabelUnknownMetadataUsesSerdeJSONNumberFormatting(t *testing.T) {
	var entry FileEntry
	input := `{"type":"label","targetId":"node","future":1e2}`
	if err := json.Unmarshal([]byte(input), &entry); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"label","targetId":"node","id":null,"parentId":null,"timestamp":null,"future":100.0}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestSessionInfoUnknownMetadataUsesSerdeJSONNumberFormatting(t *testing.T) {
	var entry FileEntry
	input := `{"type":"session_info","name":"hello","label":1e2,"future":{"n":1e2,"v":[-0,1.20]}}`
	if err := json.Unmarshal([]byte(input), &entry); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"session_info","name":"hello","id":null,"parentId":null,"timestamp":null,"label":100.0,"future":{"n":100.0,"v":[-0.0,1.2]}}`
	if string(got) != want || entry.Unknown {
		t.Fatalf("got %s unknown=%v, want %s", got, entry.Unknown, want)
	}
}

func TestHeaderAndLabelFileEntryCanonicalization(t *testing.T) {
	cases := []struct {
		input, want string
		unknown     bool
	}{
		{`{"type":"session","id":"s","timestamp":"t","cwd":"/","version":null,"git":{"branch":null,"repoUrl":"url","extra":1},"future":1}`, `{"type":"session","id":"s","timestamp":"t","cwd":"/","git":{"repoUrl":"url"},"future":1}`, false},
		{`{"type":"session","id":"s","timestamp":"t","cwd":"/","git":{"Branch":"wrong","repoURL":"wrong","commit":"right"}}`, `{"type":"session","id":"s","timestamp":"t","cwd":"/","git":{"commit":"right"}}`, false},
		{`{"type":"label","targetId":"node","label":null,"future":1}`, `{"type":"label","targetId":"node","id":null,"parentId":null,"timestamp":null,"future":1}`, false},
		{`{"type":"label","targetId":"node","name":1e2}`, `{"type":"label","targetId":"node","id":null,"parentId":null,"timestamp":null,"name":100.0}`, false},
		{`{"type":"label","targetId":"node","id":12}`, `{"type":"label","targetId":"node","id":12}`, true},
	}
	for _, tc := range cases {
		var entry FileEntry
		if err := json.Unmarshal([]byte(tc.input), &entry); err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want || entry.Unknown != tc.unknown {
			t.Errorf("input %s: got %s unknown=%v, want %s unknown=%v", tc.input, got, entry.Unknown, tc.want, tc.unknown)
		}
	}
}
