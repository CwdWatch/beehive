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
		return nil
	}
	model := PickerModelFromConnectionState(raw)
	if model == nil {
		return nil
	}
	level, _ := state["thinkingLevel"].(string)
	if level == "" {
		level = "off"
	}
	levels := []string{}
	if list, ok := state["availableThinkingLevels"].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok {
				levels = append(levels, s)
			}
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
	if reflect.DeepEqual(*published, options) {
		return false
	}
	*published = append((*published)[:0], options...)
	value := map[string]any{"sessionUpdate": "config_option_update", "configOptions": options}
	return producer.Publish(value, turn, BeehiveEvent, nil)
}
