package daemon

import (
	"fmt"
	"reflect"
	"sync"
)

type AcpHostedConfig struct {
	Queue     sync.Mutex
	Published []SessionConfigOption
	Models    []PickerModelChoice
}
type AcpWireConfigErrorKind uint8

const (
	AcpWireConfigInvalidParams AcpWireConfigErrorKind = iota
	AcpWireConfigInternal
)

type AcpWireConfigError struct {
	Kind    AcpWireConfigErrorKind
	Message string
}

func (e AcpWireConfigError) Error() string { return e.Message }
func (e AcpWireConfigError) Response(id any) map[string]any {
	if e.Kind == AcpWireConfigInvalidParams {
		return ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": e.Message})
	}
	return ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": e.Message})
}
func AcpInvalidConfig(reason string) AcpWireConfigError {
	return AcpWireConfigError{AcpWireConfigInvalidParams, reason}
}
func AcpInternalConfig(details string) AcpWireConfigError {
	return AcpWireConfigError{AcpWireConfigInternal, details}
}

// AcpPickerOptionsFromState adapts worker connection-state fields into picker options.
func AcpPickerOptionsFromState(state map[string]any, models []PickerModelChoice) []SessionConfigOption {
	raw, ok := state["model"].(map[string]any)
	if !ok {
		return []SessionConfigOption{}
	}
	model := PickerModelFromConnectionState(raw)
	if model == nil {
		return []SessionConfigOption{}
	}
	level, ok := state["thinkingLevel"].(string)
	if !ok {
		level = "off"
	}
	levels := []string{}
	if list, ok := state["availableThinkingLevels"].([]any); ok {
		parsed := make([]string, 0, len(list))
		valid := true
		for _, v := range list {
			s, ok := v.(string)
			if !ok {
				valid = false
				break
			}
			parsed = append(parsed, s)
		}
		if valid {
			levels = parsed
		}
	}
	return SessionConfigOptions(model, level, levels, models)
}

// AcpValidateModelChoice rejects stale or unavailable model picker values.
func AcpValidateModelChoice(value string, current *PickerModel, models []PickerModelChoice) (PickerModelChoice, bool, error) {
	if current != nil && ModelValue(current.Provider, current.ID) == value {
		return PickerModelChoice{current.ID, current.Name, current.Provider}, true, nil
	}
	for _, m := range models {
		if ModelValue(m.Provider, m.ID) == value {
			return m, false, nil
		}
	}
	return PickerModelChoice{}, false, AcpInvalidConfig(fmt.Sprintf("Unavailable model: %s", value))
}

// AcpValidateThinkingChoice checks the map-driven supported-level contract.
func AcpValidateThinkingChoice(value string, levels []string) error {
	supported := false
	selectable := false
	for _, level := range levels {
		if level != "off" {
			selectable = true
		}
		if level == value {
			supported = true
		}
	}
	if !selectable || !supported {
		return AcpInvalidConfig(fmt.Sprintf("Unsupported reasoning effort: %s", value))
	}
	return nil
}

// AcpPublishConfigOptions emits only changed picker state and records it atomically.
func AcpPublishConfigOptions(published *[]SessionConfigOption, options []SessionConfigOption, producer *AcpUpdateProducer, turn uint64) bool {
	if (len(*published) == 0 && len(options) == 0) || reflect.DeepEqual(*published, options) {
		return false
	}
	*published = append([]SessionConfigOption{}, options...)
	value := map[string]any{"sessionUpdate": "config_option_update", "configOptions": options}
	return producer.Publish(value, turn, BeehiveEvent, nil)
}

// AcpConfigWire abstracts the worker requests used by the config picker.
// Implementations preserve the daemon protocol's error and success semantics.
type AcpConfigWire interface {
	GetConnectionState(activeSessionID string) (map[string]any, error)
	GetAvailableModels(activeSessionID string) ([]PickerModelChoice, error)
	SetModel(activeSessionID, provider, modelID string) error
	SetThinkingLevel(activeSessionID, level string) error
}

// AcpApplyWireConfig validates and applies a picker selection through worker commands.
func AcpApplyWireConfig(wire AcpConfigWire, sessionID string, config *AcpHostedConfig, configID string, value any) error {
	text, ok := value.(string)
	if !ok {
		return AcpInvalidConfig(fmt.Sprintf("Invalid configuration option: %s", configID))
	}
	switch configID {
	case "model":
		state, err := wire.GetConnectionState(sessionID)
		if err != nil {
			return AcpInternalConfig("the worker's live state could not be read; try again")
		}
		raw, _ := state["model"].(map[string]any)
		current := PickerModelFromConnectionState(raw)
		if current != nil && ModelValue(current.Provider, current.ID) == text {
			return nil
		}
		models, err := wire.GetAvailableModels(sessionID)
		if err != nil {
			return AcpInvalidConfig("Model discovery is unavailable; try again later")
		}
		model, _, err := AcpValidateModelChoice(text, current, models)
		if err != nil {
			return err
		}
		if err = wire.SetModel(sessionID, model.Provider, model.ID); err != nil {
			return AcpInternalConfig(err.Error())
		}
		config.Models = models
		return nil
	case "thought_level":
		state, err := wire.GetConnectionState(sessionID)
		if err != nil {
			return AcpInternalConfig("the worker's live state could not be read; try again")
		}
		raw, ok := state["availableThinkingLevels"].([]any)
		if !ok {
			return AcpInternalConfig("the worker's state did not answer the supported levels; try again")
		}
		levels := make([]string, 0, len(raw))
		for _, item := range raw {
			level, ok := item.(string)
			if !ok {
				return AcpInternalConfig("the worker's state did not answer the supported levels; try again")
			}
			levels = append(levels, level)
		}
		if err := AcpValidateThinkingChoice(text, levels); err != nil {
			return err
		}
		if err := wire.SetThinkingLevel(sessionID, text); err != nil {
			return AcpInternalConfig(err.Error())
		}
		return nil
	default:
		return AcpInvalidConfig(fmt.Sprintf("Invalid configuration option: %s", configID))
	}
}

// AcpRefreshWireConfig recomputes options and publishes only a changed set.
func AcpRefreshWireConfig(wire AcpConfigWire, sessionID string, config *AcpHostedConfig, producer *AcpUpdateProducer, turn uint64) ([]SessionConfigOption, error) {
	state, err := wire.GetConnectionState(sessionID)
	if err != nil {
		return nil, AcpInternalConfig("the post-apply refresh failed: the worker's live state could not be read")
	}
	options := AcpPickerOptionsFromState(state, config.Models)
	AcpPublishConfigOptions(&config.Published, options, producer, turn)
	return options, nil
}
