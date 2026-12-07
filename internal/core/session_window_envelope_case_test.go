package core

import (
	"encoding/json"
	"testing"
)

func TestWindowEnvelopeUsesExactEntryFields(t *testing.T) {
	var got windowEnvelope
	input := []byte(`{"type":"message","TYPE":"custom","id":"leaf","ID":"wrong","parentId":"parent","PARENTID":"wrong"}`)
	if err := json.Unmarshal(input, &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != "message" || got.ID == nil || *got.ID != "leaf" || got.ParentID == nil || *got.ParentID != "parent" {
		t.Fatalf("case-folded entry fields: %+v", got)
	}
}
