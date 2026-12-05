package ai

import (
	"encoding/json"
	"reflect"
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
