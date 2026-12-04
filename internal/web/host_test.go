package web

import (
	"encoding/json"
	"testing"
)

func TestFlowRequestSerdeShapes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{{`{"kind":"providerKey","provider":"openai","key":"secret"}`, `{"kind":"providerKey","provider":"openai","key":"secret"}`}, {`{"kind":"providerLogin","provider":"openai"}`, `{"kind":"providerLogin","provider":"openai"}`}, {`{"kind":"mcpPaste","server":"example"}`, `{"kind":"mcpPaste","server":"example"}`}, {`{"kind":"mcpKey","credential":"search"}`, `{"kind":"mcpKey","credential":"search"}`}}
	for _, tc := range cases {
		var req FlowRequest
		if err := json.Unmarshal([]byte(tc.in), &req); err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("got %s want %s", got, tc.want)
		}
	}
}
func TestFlowOutcomeSerdeShape(t *testing.T) {
	for _, tc := range []struct {
		value FlowOutcome
		want  string
	}{{FlowOutcome{Kind: "status", Message: "done"}, `{"kind":"status","message":"done"}`}, {FlowOutcome{Kind: "error", Message: "bad"}, `{"kind":"error","message":"bad"}`}, {FlowOutcome{Kind: "cancelled"}, `{"kind":"cancelled"}`}} {
		got, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("got %s want %s", got, tc.want)
		}
	}
}
func TestProviderRowIncludesNullStatus(t *testing.T) {
	got, err := json.Marshal(ProviderRow{ID: "p", Name: "Provider", AuthType: AuthOauth})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"id":"p","name":"Provider","authType":"oauth","status":null,"configured":false,"available":false}` {
		t.Fatalf("got %s", got)
	}
}
