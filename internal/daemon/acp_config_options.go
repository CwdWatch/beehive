package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

type SessionConfigSelectOption struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}
type SessionConfigOption struct {
	ID           string                      `json:"id"`
	Name         string                      `json:"name"`
	Kind         string                      `json:"type"`
	Category     string                      `json:"category"`
	CurrentValue string                      `json:"currentValue"`
	Options      []SessionConfigSelectOption `json:"options"`
}
type PickerModel struct {
	ID        string
	Name      string
	Provider  string
	Reasoning bool
}

func PickerModelFromModel(model types.Model) PickerModel {
	return PickerModel{ID: model.ID, Name: model.Name, Provider: model.Provider, Reasoning: model.Reasoning}
}

func PickerModelFromConnectionState(value map[string]any) *PickerModel {
	id, ok := value["id"].(string)
	if !ok {
		return nil
	}
	provider, ok := value["provider"].(string)
	if !ok {
		return nil
	}
	name, _ := value["name"].(string)
	reasoning, _ := value["reasoning"].(bool)
	return &PickerModel{ID: id, Name: name, Provider: provider, Reasoning: reasoning}
}
func ModelValue(provider, modelID string) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode([]string{provider, modelID})
	value := strings.TrimSuffix(buf.String(), "\n")
	var result strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+1 < len(value) {
			if value[i+1] == '\\' {
				result.WriteString(value[i : i+2])
				i++
				continue
			}
			if strings.HasPrefix(value[i:], `\u2028`) || strings.HasPrefix(value[i:], `\u2029`) {
				if value[i+5] == '8' {
					result.WriteRune('\u2028')
				} else {
					result.WriteRune('\u2029')
				}
				i += 5
				continue
			}
		}
		result.WriteByte(value[i])
	}
	return result.String()
}

// PickerModelChoice is a discovered model's display identity.
type PickerModelChoice struct{ ID, Name, Provider string }

func SessionConfigOptions(model *PickerModel, thinkingLevel string, availableLevels []string, models []PickerModelChoice) []SessionConfigOption {
	if model == nil {
		return []SessionConfigOption{}
	}
	options := []SessionConfigSelectOption{}
	slots := map[string]int{}
	add := func(m PickerModelChoice) {
		v := ModelValue(m.Provider, m.ID)
		if i, ok := slots[v]; ok {
			options[i].Name = fmt.Sprintf("%s (%s)", m.Name, m.Provider)
		} else {
			slots[v] = len(options)
			options = append(options, SessionConfigSelectOption{v, fmt.Sprintf("%s (%s)", m.Name, m.Provider)})
		}
	}
	for _, m := range models {
		add(m)
	}
	add(PickerModelChoice{model.ID, model.Name, model.Provider})
	result := []SessionConfigOption{{ID: "model", Name: "Model", Kind: "select", Category: "model", CurrentValue: ModelValue(model.Provider, model.ID), Options: options}}
	selectable := false
	for _, level := range availableLevels {
		if level != "off" {
			selectable = true
			break
		}
	}
	if selectable {
		levels := make([]SessionConfigSelectOption, 0, len(availableLevels))
		for _, level := range availableLevels {
			levels = append(levels, SessionConfigSelectOption{level, level})
		}
		result = append(result, SessionConfigOption{ID: "thought_level", Name: "Reasoning effort", Kind: "select", Category: "thought_level", CurrentValue: thinkingLevel, Options: levels})
	}
	return result
}
func SessionConfigOptionsFromModels(model *PickerModel, thinkingLevel string, availableLevels []string, models []types.Model) []SessionConfigOption {
	choices := make([]PickerModelChoice, 0, len(models))
	for _, candidate := range models {
		choices = append(choices, PickerModelChoice{ID: candidate.ID, Name: candidate.Name, Provider: candidate.Provider})
	}
	return SessionConfigOptions(model, thinkingLevel, availableLevels, choices)
}

func ConfigOptionsValue(options []SessionConfigOption) map[string]any {
	return map[string]any{"configOptions": options}
}

// PublishConfigOptions publishes a changed picker set and atomically records
// the value as the connection's last published state.
func PublishConfigOptions(producer *AcpUpdateProducer, published *sync.Mutex, current *[]SessionConfigOption, options []SessionConfigOption) bool {
	published.Lock()
	defer published.Unlock()
	if (len(*current) == 0 && len(options) == 0) || reflect.DeepEqual(*current, options) {
		return false
	}
	*current = append([]SessionConfigOption{}, options...)
	return producer.Publish(map[string]any{"sessionUpdate": "config_option_update", "configOptions": options}, 0, BeehiveEvent, nil)
}
