package core

import (
	"encoding/json"
	"testing"
)

func TestAuthStorageDataPreservesKeyOrder(t *testing.T) {
	var d AuthStorageData
	if err := json.Unmarshal([]byte(`{"z":{"v":1},"a":{"v":2}}`), &d); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"z":{"v":1},"a":{"v":2}}` {
		t.Fatalf("auth document changed: %s", encoded)
	}
	if got := d.Keys(); len(got) != 2 || got[0] != "z" || got[1] != "a" {
		t.Fatalf("keys=%v", got)
	}
}
