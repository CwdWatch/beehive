package types

import (
	"encoding/json"
	"testing"
)

func TestOrderedObjectRoundTripKeepsUnknownFieldOrder(t *testing.T) {
	var o OrderedObject
	if err := json.Unmarshal([]byte(`{"future":1,"known":"x"}`), &o); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"future":1,"known":"x"}` {
		t.Fatalf("got %s", b)
	}
}
func TestJsNumberIntegralWireFormat(t *testing.T) {
	b, err := json.Marshal(JsNumber(4))
	if err != nil || string(b) != "4" {
		t.Fatalf("%s %v", b, err)
	}
}

func TestJsNumberRejectsNullWithWhitespace(t *testing.T) {
	var value JsNumber
	if err := json.Unmarshal([]byte(" null "), &value); err == nil {
		t.Fatal("accepted null as a JavaScript number")
	}
}

func TestJsNumberNegativeZeroWireFormat(t *testing.T) {
	var value JsNumber
	if err := json.Unmarshal([]byte("-0"), &value); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(value)
	if err != nil || string(got) != "0" {
		t.Fatalf("wire value=%s, err=%v", got, err)
	}
}
