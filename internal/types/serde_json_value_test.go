package types

import (
	"encoding/json"
	"testing"
)

func TestNormalizeSerdeJSONValue(t *testing.T) {
	input := json.RawMessage(`{"a":1,"b":[1e0,-0,1e-6],"a":{"x":2,"x":3}}`)
	got, err := NormalizeSerdeJSONValue(input)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":{"x":3},"b":[1.0,-0.0,1e-6]}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
