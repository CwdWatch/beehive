package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProviderStatusDeepseekPreservesEmptyCurrency(t *testing.T) {
	var body map[string]any
	if err := json.Unmarshal([]byte(`{"balance_infos":[{"currency":"","total_balance":"5.00"}]}`), &body); err != nil {
		t.Fatal(err)
	}
	got := ParseDeepseek(body)
	want := APIAccount{Balance: &Balance{Amount: 5, Currency: ""}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v with balance %#v, want %#v with balance %#v", got, got.Balance, want, want.Balance)
	}
}
