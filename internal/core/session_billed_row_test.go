package core

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBilledModelUsageRequiredFields(t *testing.T) {
	model := [2]string{"provider", "model"}
	want := &BilledRow{Usage: types.Usage{Input: 2, TotalTokens: 2}, Model: &model}
	cases := []struct {
		name, kind, line string
		want             *BilledRow
	}{
		{"unknown nested case variant", "custom", `{"customType":"model_usage","data":{"provider":"provider","modelId":"model","usage":{"input":2,"totalTokens":2},"Usage":"ignored"}}`, want},
		{"unknown case variant", "compaction", `{"usage":{"input":2},"Usage":"ignored"}`, &BilledRow{Usage: types.Usage{Input: 2}}},
		{"valid", "custom", `{"customType":"model_usage","data":{"provider":"provider","modelId":"model","usage":{"input":2,"totalTokens":2}}}`, want},
		{"missing usage", "custom", `{"customType":"model_usage","data":{"provider":"provider","modelId":"model"}}`, nil},
		{"null usage", "custom", `{"customType":"model_usage","data":{"provider":"provider","modelId":"model","usage":null}}`, nil},
		{"missing provider", "custom", `{"customType":"model_usage","data":{"modelId":"model","usage":{}}}`, nil},
		{"null provider", "custom", `{"customType":"model_usage","data":{"provider":null,"modelId":"model","usage":{}}}`, nil},
		{"missing model", "custom", `{"customType":"model_usage","data":{"provider":"provider","usage":{}}}`, nil},
		{"null model", "custom", `{"customType":"model_usage","data":{"provider":"provider","modelId":null,"usage":{}}}`, nil},
		{"empty model allowed", "custom", `{"customType":"model_usage","data":{"provider":"","modelId":"model","usage":{"input":2,"totalTokens":2}}}`, &BilledRow{Usage: types.Usage{Input: 2, TotalTokens: 2}}},
		{"invalid data on compaction", "compaction", `{"usage":{"input":2},"data":{}}`, nil},
		{"null data on compaction", "compaction", `{"usage":{"input":2},"data":null}`, &BilledRow{Usage: types.Usage{Input: 2}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var fields map[string]any
			if err := json.Unmarshal([]byte(tc.line), &fields); err != nil {
				t.Fatal(err)
			}
			for name, got := range map[string]*BilledRow{"line": BilledLine(tc.kind, tc.line), "fields": BilledFields(tc.kind, fields)} {
				if !reflect.DeepEqual(got, tc.want) {
					t.Errorf("%s: got %#v, want %#v", name, got, tc.want)
				}
			}
		})
	}
}

func TestBilledFileEntryRequiresExactTypeField(t *testing.T) {
	entry := json.RawMessage(`{"Type":"compaction","usage":{"input":100,"output":10,"cacheRead":20,"cacheWrite":30,"totalTokens":160,"cost":{"total":1.25}}}`)
	if got := BilledFileEntry(entry); got != nil {
		t.Fatalf("unknown Type field billed a row: %#v", got)
	}
}
