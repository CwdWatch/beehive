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

func TestRoutingPreservesExplicitEmptyListsAndRejectsInvalidVariants(t *testing.T) {
	var routing OpenRouterRouting
	if err := json.Unmarshal([]byte(`{"order":[],"only":[]}`), &routing); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(routing)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if string(got["order"]) != "[]" || string(got["only"]) != "[]" {
		t.Fatalf("empty lists not preserved: %s", encoded)
	}
	var absent OpenRouterRouting
	encoded, err = json.Marshal(absent)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != "{}" {
		t.Fatalf("absent lists encoded: %s", encoded)
	}
	var sort OpenRouterSort
	if err = json.Unmarshal([]byte(`null`), &sort); err == nil {
		t.Fatal("accepted null sort")
	}
	var threshold OpenRouterThreshold
	if err = json.Unmarshal([]byte(`null`), &threshold); err == nil {
		t.Fatal("accepted null threshold")
	}
	var collection DataCollection
	if err = json.Unmarshal([]byte(`"unknown"`), &collection); err == nil {
		t.Fatal("accepted unknown data-collection value")
	}
	var number JsNumber
	if err = json.Unmarshal([]byte(`null`), &number); err == nil {
		t.Fatal("accepted null number")
	}
}

func TestRoutingStructsRejectNullAndAcceptWhitespaceAroundVariants(t *testing.T) {
	for _, target := range []any{&OpenRouterRouting{}, &OpenRouterMaxPrice{}, &VercelGatewayRouting{}} {
		if err := json.Unmarshal([]byte("null"), target); err == nil {
			t.Fatalf("accepted null routing object into %T", target)
		}
	}
	var routing OpenRouterRouting
	if err := json.Unmarshal([]byte(`{"sort":  "price", "preferredMinThroughput":  12.5}`), &routing); err != nil {
		t.Fatal(err)
	}
	if routing.Sort == nil || routing.Sort.Metric == nil || *routing.Sort.Metric != "price" || routing.PreferredMinThroughput == nil || routing.PreferredMinThroughput.Scalar == nil {
		t.Fatalf("decoded routing=%+v", routing)
	}
}
