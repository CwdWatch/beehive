package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestOpenRouterUntaggedRoutingWireShapes(t *testing.T) {
	cases := []string{`{"sort":"price","maxPrice":{"prompt":"0.2","completion":0.4},"preferredMinThroughput":12.5}`, `{"sort":{"by":"throughput","partition":"free"},"preferredMaxLatency":{"p50":12,"p90":24}}`}
	for _, s := range cases {
		var v OpenRouterRouting
		if e := json.Unmarshal([]byte(s), &v); e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		var a, bv any
		_ = json.Unmarshal([]byte(s), &a)
		_ = json.Unmarshal(b, &bv)
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(bv)
		if !bytes.Equal(x, y) {
			t.Fatalf("%s => %s", s, b)
		}
	}
}
