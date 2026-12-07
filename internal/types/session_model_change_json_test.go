package types

import (
	"encoding/json"
	"testing"
)

func TestRootModelChangeCanonicalization(t *testing.T) {
	var e FileEntry
	if err := json.Unmarshal([]byte(`{"type":"model_change","id":"x","timestamp":"t","provider":"p","modelId":"m"}`), &e); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"model_change","provider":"p","modelId":"m","id":"x","parentId":null,"timestamp":"t"}`
	if string(b) != want {
		t.Fatalf("got %s, want %s", b, want)
	}
}
