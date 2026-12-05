package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestEmitEventsStopsAfterFirstRejectedEvent(t *testing.T) {
	events := []EngineEvent{{Type: "one", Payload: json.RawMessage(`1`)}, {Type: "two", Payload: json.RawMessage(`2`)}, {Type: "three", Payload: json.RawMessage(`3`)}}
	var got []string
	if EmitEvents(events, func(event EngineEvent) bool {
		got = append(got, event.Type)
		return event.Type != "two"
	}) {
		t.Fatal("EmitEvents reported success after rejection")
	}
	if !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatalf("events emitted %v", got)
	}
}
