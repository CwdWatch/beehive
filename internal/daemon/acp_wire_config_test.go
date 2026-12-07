package daemon

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

type acpConfigFixture struct {
	AcpIncomingBackend
	current string
	sets    int
}

func (b *acpConfigFixture) GetConnectionState(string) (map[string]any, error) {
	return map[string]any{"model": map[string]any{"id": b.current, "name": b.current, "provider": "fixture"}}, nil
}
func (*acpConfigFixture) GetAvailableModels(string) ([]PickerModelChoice, error) {
	return []PickerModelChoice{{ID: "old", Name: "old", Provider: "fixture"}, {ID: "new", Name: "new", Provider: "fixture"}}, nil
}
func (b *acpConfigFixture) SetModel(_, _, model string) error {
	b.current = model
	b.sets++
	return nil
}

func TestAcpSetConfigReturnsRefreshedOptionsAndRefusesClosingSession(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	sink := make(AcpFrameSink, 4)
	producer := NewAcpUpdateProducer("saved", sink)
	producer.CommitSessionNewResponse()
	defer producer.Close()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "saved", DaemonActiveSessionID: "active", Config: &AcpHostedConfig{}, Producer: producer})
	backend := &acpConfigFixture{current: "old"}
	params := map[string]any{"sessionId": "saved", "configId": "model", "value": ModelValue("fixture", "new")}
	incoming := Incoming{Request: true, ID: 1, Method: "session/set_config_option", Params: params}
	AcpHandleIncoming(incoming, "fixture", state, backend, sink)
	if len(sink) != 2 {
		t.Fatalf("want update followed by response, got %d frames", len(sink))
	}
	update := <-sink
	if update["method"] != "session/update" {
		t.Fatalf("first frame = %#v", update)
	}
	models, _ := backend.GetAvailableModels("active")
	want := ConfigOptionsValue(SessionConfigOptions(&PickerModel{ID: "new", Name: "new", Provider: "fixture"}, "off", nil, models))
	if got := (<-sink)["result"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("config response = %#v, want %#v", got, want)
	}
	state.AcpCloseHostedSession("saved")
	params["value"] = ModelValue("fixture", "old")
	AcpHandleIncoming(incoming, "fixture", state, backend, sink)
	if got := <-sink; !reflect.DeepEqual(got, AcpInvalidConfig("ACP session is closed or closing").Response(1)) || backend.sets != 1 {
		t.Fatalf("closing session was not refused: %#v (sets=%d)", got, backend.sets)
	}
}

type acpStateFailureFixture struct {
	acpConfigFixture
}

func (*acpStateFailureFixture) GetConnectionState(string) (map[string]any, error) {
	return nil, errors.New("state unavailable")
}

func TestAcpModelSelectionDiscoversAfterStateFailure(t *testing.T) {
	wire := &acpStateFailureFixture{}
	config := &AcpHostedConfig{}
	if err := AcpApplyWireConfig(wire, "active", config, "model", ModelValue("fixture", "new")); err != nil {
		t.Fatal(err)
	}
	if wire.current != "new" || wire.sets != 1 || len(config.Models) != 2 {
		t.Fatalf("discovery or model selection failed: wire=%+v models=%+v", wire, config.Models)
	}
	if err := AcpApplyWireConfig(wire, "active", config, "thought_level", "high"); err != AcpInternalConfig("the worker's live state could not be read; try again") {
		t.Fatalf("thought level state error = %v", err)
	}
}

func TestAcpWireConfigValidatesAvailableChoices(t *testing.T) {
	m := PickerModelChoice{"x", "Model", "p"}
	if _, _, err := AcpValidateModelChoice(ModelValue("p", "x"), nil, []PickerModelChoice{m}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcpValidateModelChoice("missing", nil, []PickerModelChoice{m}); err == nil {
		t.Fatal("accepted missing model")
	}
	if err := AcpValidateThinkingChoice("high", []string{"off", "high"}); err != nil {
		t.Fatal(err)
	}
	if err := AcpValidateThinkingChoice("off", []string{"off"}); err == nil {
		t.Fatal("accepted off-only picker")
	}
}

func TestAcpConfigRefreshIsConnectionScoped(t *testing.T) {
	sink := make(AcpFrameSink, 1)
	producer := NewAcpUpdateProducer("saved", sink)
	producer.CommitSessionNewResponse()
	defer producer.Close()
	wire := &acpConfigFixture{current: "old"}
	if _, err := AcpRefreshWireConfig(wire, "active", &AcpHostedConfig{}, producer, 7); err != nil {
		t.Fatal(err)
	}
	frame := <-sink
	params := frame["params"].(map[string]any)
	update := params["update"].(map[string]any)
	meta := update["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	if got := meta["promptTurnId"]; got != json.Number("0") {
		t.Fatalf("config update promptTurnId = %v, want 0", got)
	}
}

func TestAcpPickerOptionsFromStateDiscardsMalformedThinkingLevels(t *testing.T) {
	state := map[string]any{
		"model":                   map[string]any{"id": "m", "name": "Model", "provider": "p"},
		"thinkingLevel":           "high",
		"availableThinkingLevels": []any{"off", 3, "high"},
	}
	options := AcpPickerOptionsFromState(state, nil)
	if len(options) != 1 || options[0].ID != "model" {
		t.Fatalf("malformed level list should omit the reasoning picker, got %#v", options)
	}
}
