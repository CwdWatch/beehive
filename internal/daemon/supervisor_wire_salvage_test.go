package daemon

import "testing"

func TestSalvageCommandIDAndTypeForEnvelopeAndBareCommand(t *testing.T) {
	id := SalvageID(`{"id":"req-7","command":{"type":"attach"}}`)
	if id == nil || *id != "req-7" {
		t.Fatalf("id: %v", id)
	}
	typ := SalvageCommandType(`{"id":"req-7","command":{"type":"attach"}}`)
	if typ == nil || *typ != "attach" {
		t.Fatalf("type: %v", typ)
	}
	typ = SalvageCommandType(`{"type":"ping"}`)
	if typ == nil || *typ != "ping" {
		t.Fatalf("bare type: %v", typ)
	}
	if SalvageID(`not-json`) != nil || SalvageCommandType(`[]`) != nil {
		t.Fatal("invalid lines must not salvage fields")
	}
}
