package daemon

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestModelSwitchControllerPersistsAndNotifiesAfterSwitch(t *testing.T) {
	var calls []string
	controller := ModelSwitchController{
		RequireCreated: func(command string) error { calls = append(calls, "created:"+command); return nil },
		ResolveModel: func(provider, model string) (*types.Model, string, error) {
			calls = append(calls, "resolve")
			return &types.Model{Provider: "openai", ID: "gpt"}, "", nil
		},
		SwitchModel:          func(model types.Model) bool { calls = append(calls, "switch"); return true },
		PersistModelChange:   func(provider, model string) error { calls = append(calls, "row"); return nil },
		PersistModelDefaults: func(provider, model string) error { calls = append(calls, "settings"); return nil },
		ClampServiceTier:     func() { calls = append(calls, "clamp") }, PushRoster: func() { calls = append(calls, "roster") },
	}
	response := controller.SetModel(json.RawMessage(`{"provider":"openai","modelId":"gpt"}`))
	if !response.Success {
		t.Fatalf("unexpected refusal: %s", response.Error)
	}
	want := []string{"created:set_model", "resolve", "switch", "row", "settings", "clamp", "roster"}
	if len(calls) != len(want) {
		t.Fatalf("calls=%v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls=%v", calls)
		}
	}
}

func TestParseThinkingLevelAndModelSelection(t *testing.T) {
	if got, err := ParseThinkingLevel("xhigh"); err != nil || got != "xhigh" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := ParseThinkingLevel("bogus"); err == nil {
		t.Fatal("expected invalid level error")
	}
	got, err := ParseModelSelectionPayload(json.RawMessage(`{"provider":"openai","modelId":"gpt"}`))
	if err != nil || got.Provider != "openai" || got.ModelID != "gpt" {
		t.Fatalf("got %#v, %v", got, err)
	}
}
