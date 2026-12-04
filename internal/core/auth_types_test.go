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

func TestAuthCredentialTaggedFormats(t *testing.T) {
	cases := []struct{ input, want string }{
		{`{"type":"api_key","key":"sk"}`, `{"type":"api_key","key":"sk"}`},
		{`{"type":"mcp_static_token","bearer":"tok"}`, `{"type":"mcp_static_token","bearer":"tok"}`},
		{`{"type":"oauth","access":"a","refresh":null,"expires":123}`, `{"type":"oauth","access":"a","refresh":null,"expires":123}`},
	}
	for _, tc := range cases {
		var c AuthCredential
		if err := json.Unmarshal([]byte(tc.input), &c); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != tc.want {
			t.Errorf("got %s want %s", b, tc.want)
		}
	}
}
