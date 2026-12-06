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

func TestAuthStoragePreservesUnknownCredentialFields(t *testing.T) {
	content := `{"custom":{"type":"future","extra":[1,2]},"known":{"type":"api_key","key":"synthetic","access":42}}`
	data, err := ParseStorageData(&content)
	if err != nil {
		t.Fatal(err)
	}
	credential, ok := data.Credential("known")
	if !ok || credential.Key != "synthetic" {
		t.Fatalf("known credential = %#v, %v", credential, ok)
	}
	data.Insert("another", AuthCredential{Type: "api_key", Key: "other"})
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"custom":{"type":"future","extra":[1,2]},"known":{"type":"api_key","key":"synthetic","access":42},"another":{"type":"api_key","key":"other"}}`
	if string(encoded) != want {
		t.Fatalf("got %s, want %s", encoded, want)
	}
}

func TestAuthCredentialFieldNamesAreCaseSensitive(t *testing.T) {
	for _, input := range []string{
		`{"Type":"api_key","key":"synthetic"}`,
		`{"type":"api_key","Key":"synthetic"}`,
	} {
		var credential AuthCredential
		if err := json.Unmarshal([]byte(input), &credential); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	var credential AuthCredential
	if err := json.Unmarshal([]byte(`{"type":"oauth","access":"a","expires":1,"AccountId":"wrong"}`), &credential); err != nil || credential.AccountID != nil {
		t.Fatalf("credential = %#v, error = %v", credential, err)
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

func TestAuthStorageRemovalUsesRustSwapOrder(t *testing.T) {
	content := `{"first":1,"second":2,"third":3,"fourth":4}`
	data, err := ParseStorageData(&content)
	if err != nil {
		t.Fatal(err)
	}
	data.Remove("second")
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), `{"first":1,"fourth":4,"third":3}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
