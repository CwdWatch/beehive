package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

var thinkingLevels = [...]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// ParseThinkingLevel validates the wire-level spelling accepted by set_thinking_level.
func ParseThinkingLevel(value string) (string, error) {
	for _, level := range thinkingLevels {
		if value == level {
			return level, nil
		}
	}
	return "", fmt.Errorf("Invalid thinking level %q. Valid values: %s", value, strings.Join(thinkingLevels[:], ", "))
}

// ModelSelectionPayload is the set_model wire request body.
type ModelSelectionPayload struct {
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
}

func ParseModelSelectionPayload(payload json.RawMessage) (ModelSelectionPayload, error) {
	var request ModelSelectionPayload
	if err := json.Unmarshal(payload, &request); err != nil {
		return request, err
	}
	if request.Provider == "" {
		return request, fmt.Errorf("set_model requires a provider")
	}
	if request.ModelID == "" {
		return request, fmt.Errorf("set_model requires a modelId")
	}
	return request, nil
}

// ModelSwitchController supplies the daemon worker's stateful seams while keeping
// command ordering and wire behavior in this package.
type ModelSwitchController struct {
	Gate                   *sync.Mutex
	RequireCreated         func(command string) error
	ResolveModel           func(provider, modelID string) (*types.Model, string, error) // model, refusal text
	RefuseModel            func(command, provider, modelID string) (string, bool)
	SwitchModel            func(model types.Model) bool
	PersistModelChange     func(provider, modelID string) error
	PersistModelDefaults   func(provider, modelID string) error
	ClampServiceTier       func()
	PushRoster             func()
	SwitchThinking         func(level string) (effective string, supported bool)
	CurrentThinking        func() string
	ModelSupportsReasoning func() bool
	PersistThinkingChange  func(level string) error
	PersistThinkingDefault func(level string) error
}
type ModelSwitchResult struct {
	Success   bool            `json:"success"`
	Error     string          `json:"error,omitempty"`
	ErrorInfo map[string]any  `json:"errorInfo,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

func (c *ModelSwitchController) SetModel(payload json.RawMessage) ModelSwitchResult {
	if c.RequireCreated != nil {
		if err := c.RequireCreated("set_model"); err != nil {
			return ModelSwitchResult{Error: err.Error()}
		}
	}
	if c.Gate != nil {
		c.Gate.Lock()
		defer c.Gate.Unlock()
	}
	req, err := ParseModelSelectionPayload(payload)
	if err != nil {
		return ModelSwitchResult{Error: err.Error()}
	}
	if c.ResolveModel == nil {
		return ModelSwitchResult{Error: "model registry is unavailable"}
	}
	model, resolveRefusal, err := c.ResolveModel(req.Provider, req.ModelID)
	if err != nil {
		result := ModelSwitchResult{Error: err.Error()}
		if resolveRefusal != "" {
			result.ErrorInfo = map[string]any{"modelProviderUnauthenticated": map[string]string{"provider": resolveRefusal}}
		}
		return result
	}
	result := c.applyModel("set_model", *model, nil)
	if result.Success {
		result.Data, err = json.Marshal(model)
		if err != nil {
			return ModelSwitchResult{Error: err.Error()}
		}
	}
	return result
}

// applyModel switches an already resolved model with the worker's replacement gate held.
func (c *ModelSwitchController) applyModel(command string, model types.Model, scopedThinking *string) ModelSwitchResult {
	if c.RefuseModel != nil {
		if message, refused := c.RefuseModel(command, model.Provider, model.ID); refused {
			return ModelSwitchResult{Error: message}
		}
	}
	const unsupported = "This session does not support model switching"
	if c.SwitchModel == nil || !c.SwitchModel(model) {
		return ModelSwitchResult{Error: unsupported}
	}
	if scopedThinking != nil {
		if level, err := ParseThinkingLevel(*scopedThinking); err == nil {
			if c.SwitchThinking == nil {
				return ModelSwitchResult{Error: unsupported}
			}
			if _, ok := c.SwitchThinking(level); !ok {
				return ModelSwitchResult{Error: unsupported}
			}
		}
	}
	var persistErr error
	if c.PersistModelChange != nil {
		persistErr = errors.Join(persistErr, c.PersistModelChange(model.Provider, model.ID))
	}
	if c.PersistModelDefaults != nil {
		persistErr = errors.Join(persistErr, c.PersistModelDefaults(model.Provider, model.ID))
	}
	if c.ClampServiceTier != nil {
		c.ClampServiceTier()
	}
	if c.PushRoster != nil {
		c.PushRoster()
	}
	if persistErr != nil {
		return ModelSwitchResult{Error: fmt.Sprintf("Model changed but could not be fully persisted: %v", persistErr)}
	}
	return ModelSwitchResult{Success: true}
}

func (c *ModelSwitchController) SetThinkingLevel(payload json.RawMessage) ModelSwitchResult {
	if c.RequireCreated != nil {
		if err := c.RequireCreated("set_thinking_level"); err != nil {
			return ModelSwitchResult{Error: err.Error()}
		}
	}
	var request struct {
		Level *string `json:"level"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return ModelSwitchResult{Error: err.Error()}
	}
	if request.Level == nil {
		return ModelSwitchResult{Error: "Invalid thinking level: expected a string"}
	}
	level, err := ParseThinkingLevel(*request.Level)
	if err != nil {
		return ModelSwitchResult{Error: err.Error()}
	}
	if c.SwitchThinking == nil {
		return ModelSwitchResult{Error: "This session does not support thinking levels"}
	}
	previous := ""
	if c.CurrentThinking != nil {
		previous = c.CurrentThinking()
	}
	effective, supported := c.SwitchThinking(level)
	if !supported {
		return ModelSwitchResult{Error: "This session does not support thinking levels"}
	}
	var persistErr error
	if effective != previous {
		if c.PersistThinkingChange != nil {
			persistErr = errors.Join(persistErr, c.PersistThinkingChange(effective))
		}
		if (c.ModelSupportsReasoning == nil || c.ModelSupportsReasoning() || effective != "off") && c.PersistThinkingDefault != nil {
			persistErr = errors.Join(persistErr, c.PersistThinkingDefault(effective))
		}
	}
	if effective != previous && c.PushRoster != nil {
		c.PushRoster()
	}
	if persistErr != nil {
		return ModelSwitchResult{Error: fmt.Sprintf("Thinking level changed but could not be fully persisted: %v", persistErr)}
	}
	return ModelSwitchResult{Success: true}
}
