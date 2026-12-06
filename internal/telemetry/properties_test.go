package telemetry

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestPropertiesMergeRejectsStructuredValues(t *testing.T) {
	base := NewProperties()
	base.Set("keep", "yes")
	base.Merge(Properties{"keep": "over", "bad": []any{1}})
	if got, ok := base.Get("keep"); !ok || got != "over" {
		t.Fatalf("Merge should replace primitive values, got %v", got)
	}
	if _, ok := base.Get("bad"); ok {
		t.Fatal("Merge accepted a structured value")
	}
}

func TestPropertiesMergeRetainsNestedPrimitiveMaps(t *testing.T) {
	timings := NewProperties()
	timings.Set("models", 120)
	source := NewProperties()
	source.SetMap("phase_timings", timings)
	target := NewProperties()
	target.Merge(source)
	timings.Set("models", 200)

	value, ok := target.Get("phase_timings")
	if !ok {
		t.Fatal("Merge dropped a nested primitive map")
	}
	got, ok := value.(Properties)
	if !ok || got["models"] != 120 {
		t.Fatalf("merged nested map = %#v, want an independent map with models=120", value)
	}
}

func TestPropertiesRejectNonJSONNumbers(t *testing.T) {
	properties := NewProperties()
	properties.Set("nan", math.NaN())
	properties.Set("infinite", math.Inf(1))
	properties.Set("invalid-number", json.Number("not a number"))
	if !properties.IsEmpty() {
		t.Fatalf("accepted non-JSON numbers: %#v", properties)
	}
}

func TestSanitizeCountsBaseDropsButNotBaseNormalization(t *testing.T) {
	properties := Properties{
		"build_channel":  "private-value",
		"schema_version": "invalid",
		"setting":        "private-value",
	}
	if got := Sanitize("child settings changed", properties); got != 2 {
		t.Fatalf("adjusted = %d, want 2", got)
	}
	want := Properties{"build_channel": "unknown", "setting": "models"}
	if !reflect.DeepEqual(properties, want) {
		t.Fatalf("properties = %#v, want %#v", properties, want)
	}
}

func TestPropertiesSetMapRejectsStructuredValues(t *testing.T) {
	nested := Properties{"safe": 42, "private": []any{"secret"}}
	properties := NewProperties()
	properties.SetMap("phase_timings", nested)
	want := Properties{"phase_timings": Properties{"safe": 42}}
	if !reflect.DeepEqual(properties, want) {
		t.Fatalf("properties = %#v, want %#v", properties, want)
	}
}

func TestClientRejectsStructuredBaseProperties(t *testing.T) {
	sink := NewMockSink()
	config := NewTelemetryClientConfig("install")
	config.BaseProperties = Properties{"safe": true, "private": []any{"secret"}}
	config.Sinks = []TelemetrySink{sink}
	client := NewTelemetryClient(config)
	client.Track("uncatalogued event", NewProperties())
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	events := sink.Events()
	if len(events) != 1 || !reflect.DeepEqual(events[0].Properties, Properties{"safe": true}) {
		t.Fatalf("events = %#v", events)
	}
}
