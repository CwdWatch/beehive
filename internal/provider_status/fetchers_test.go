package provider_status

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestParseDeepseekPreservesEmptyCurrency(t *testing.T) {
	var body map[string]any
	if err := json.Unmarshal([]byte(`{"is_available":true,"balance_infos":[{"currency":"","total_balance":"5.00","granted_balance":"0.00"}]}`), &body); err != nil {
		t.Fatal(err)
	}
	got := ParseDeepseek(body)
	want := APIAccount{Balance: &Balance{Amount: 5, Currency: ""}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v with balance %#v, want %#v with balance %#v", got, got.Balance, want, want.Balance)
	}
}
