package ai

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestRepairAndPartialJSON(t *testing.T) {
	input := "{\"a\":\"\\q\",\"raw\":\"x\ny\"}"
	got, err := parseJSONWithRepair(input)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"a": `\q`, "raw": "x\ny"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("value=%#v want=%#v", got, want)
	}
	cases := []struct {
		input string
		want  any
	}{
		{`{"a": "b`, map[string]any{"a": "b"}},
		{`[1, 2, 3`, []any{json.Number("1"), json.Number("2"), json.Number("3")}},
		{`{"a"}`, map[string]any{}},
		{`{"n": 12.`, map[string]any{"n": json.Number("12")}},
	}
	for _, tc := range cases {
		got, err := parsePartialJSON(tc.input)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parsePartialJSON(%q)=(%#v,%v) want %#v", tc.input, got, err, tc.want)
		}
	}
	if _, err := parsePartialJSON(`{"a": @}`); err == nil {
		t.Fatal("invalid input parsed")
	}
}
func TestStreamingJSONAccumulatorRefresh(t *testing.T) {
	a := NewStreamingJSONAccumulator(`{"a":`)
	got, ok := a.Append(`1`)
	if !ok || !reflect.DeepEqual(got, map[string]any{"a": json.Number("1")}) {
		t.Fatalf("append=(%#v,%v)", got, ok)
	}
	if _, ok := a.Flush(); ok {
		t.Fatal("clean accumulator should not flush")
	}
}

func TestRepairedPartialJSONPreservesRustNumberSemantics(t *testing.T) {
	input := `{"n":18446744073709551615,"s":"\q`
	want := map[string]any{"n": json.Number("1.8446744073709552e+19"), "s": `\q`}
	for _, ordered := range []bool{false, true} {
		got, err := parsePartialJSONMode(repairJSON(input), ordered)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var semantic map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(encoded)))
		decoder.UseNumber()
		if err := decoder.Decode(&semantic); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(semantic, want) {
			t.Errorf("ordered=%v: got %#v, want %#v", ordered, semantic, want)
		}
	}
}
