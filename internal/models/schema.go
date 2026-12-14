package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"

	"github.com/csmoke66/beehive/internal/types"
)

const maxModelCatalogModels = 20_000

type Model = types.Model
type InvalidEntries uint8

const (
	SkipInvalid InvalidEntries = iota
	Reject
)

type ModelCatalogV1 struct {
	SchemaVersion uint64
	Models        []Model
}
type catalogEntry struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	API              string             `json:"api"`
	Provider         string             `json:"provider"`
	BaseURL          string             `json:"baseUrl"`
	Reasoning        bool               `json:"reasoning"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap"`
	Input            []types.ModelInput `json:"input"`
	Cost             *catalogCost       `json:"cost"`
	ContextWindow    uint64             `json:"contextWindow"`
	MaxTokens        uint64             `json:"maxTokens"`
	Featured         *bool              `json:"featured"`
	Compat           json.RawMessage    `json:"compat"`
}
type catalogCost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cacheRead"`
	CacheWrite *float64 `json:"cacheWrite"`
}

func (cost *catalogCost) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for key, target := range map[string]**float64{"input": &cost.Input, "output": &cost.Output, "cacheRead": &cost.CacheRead, "cacheWrite": &cost.CacheWrite} {
		if value, ok := fields[key]; ok {
			if err := json.Unmarshal(value, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func ParseModelCatalog(value []byte, policy InvalidEntries) (ModelCatalogV1, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(value, &envelope); err != nil {
		return ModelCatalogV1{}, fmt.Errorf("Unsupported model catalog schema version")
	}
	versionRaw, ok := envelope["schemaVersion"]
	var version uint64
	if !ok || json.Unmarshal(versionRaw, &version) != nil || version != 1 {
		return ModelCatalogV1{}, fmt.Errorf("Unsupported model catalog schema version")
	}
	modelsRaw, ok := envelope["models"]
	var candidates []json.RawMessage
	if !ok || json.Unmarshal(modelsRaw, &candidates) != nil || len(candidates) == 0 || len(candidates) > maxModelCatalogModels {
		return ModelCatalogV1{}, fmt.Errorf("Invalid model catalog model count")
	}
	result := make([]Model, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		model, err := parseCatalogEntry(candidate)
		if err != nil {
			if policy == SkipInvalid {
				continue
			}
			return ModelCatalogV1{}, err
		}
		key := model.Provider + "\x00" + model.ID
		if _, exists := seen[key]; exists {
			return ModelCatalogV1{}, fmt.Errorf("Duplicate model catalog entry [%q,%q]", model.Provider, model.ID)
		}
		seen[key] = struct{}{}
		result = append(result, model)
	}
	if len(result) == 0 {
		return ModelCatalogV1{}, fmt.Errorf("Model catalog has no compatible entries")
	}
	return ModelCatalogV1{SchemaVersion: 1, Models: result}, nil
}
func parseCatalogEntry(raw json.RawMessage) (Model, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return Model{}, invalidCatalogEntry()
	}
	required := []string{"id", "name", "api", "provider", "baseUrl", "reasoning", "input", "cost", "contextWindow", "maxTokens"}
	for _, key := range required {
		value, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return Model{}, invalidCatalogEntry()
		}
	}
	allowed := map[string]bool{"id": true, "name": true, "api": true, "provider": true, "baseUrl": true, "reasoning": true, "thinkingLevelMap": true, "input": true, "cost": true, "contextWindow": true, "maxTokens": true, "featured": true, "compat": true}
	for key := range fields {
		if !allowed[key] {
			return Model{}, invalidCatalogEntry()
		}
	}
	// The reference parses JSON into a value before deserializing an entry, so
	// repeated object keys use only their last value rather than merging maps.
	normalized, err := json.Marshal(fields)
	if err != nil {
		return Model{}, invalidCatalogEntry()
	}
	var entry catalogEntry
	decoder := json.NewDecoder(bytes.NewReader(normalized))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&entry) != nil {
		return Model{}, invalidCatalogEntry()
	}
	if err := validateCatalogEntry(entry); err != nil {
		return Model{}, err
	}
	compatRaw := map[string]any(nil)
	var compat *types.ModelCompat
	if len(entry.Compat) > 0 && !bytes.Equal(bytes.TrimSpace(entry.Compat), []byte("null")) {
		compatDecoder := json.NewDecoder(bytes.NewReader(entry.Compat))
		compatDecoder.UseNumber()
		if compatDecoder.Decode(&compatRaw) != nil || compatRaw == nil || !IsModelCompat(entry.API, compatRaw) {
			return Model{}, invalidCatalogEntry()
		}
		// Rust parses through serde_json::Value, which resolves repeated keys at
		// every depth before preserving compat for downstream consumers.
		normalizedCompat, err := normalizeCatalogCompat(entry.Compat)
		if err != nil {
			return Model{}, invalidCatalogEntry()
		}
		var rawCompat types.OrderedObject
		if json.Unmarshal(normalizedCompat, &rawCompat) != nil {
			return Model{}, invalidCatalogEntry()
		}
		compat = &types.ModelCompat{Raw: rawCompat}
	}
	var thinkingMap map[types.ModelThinkingLevel]*string
	if entry.ThinkingLevelMap != nil {
		thinkingMap = make(map[types.ModelThinkingLevel]*string, len(entry.ThinkingLevelMap))
	}
	for key, value := range entry.ThinkingLevelMap {
		thinkingMap[types.ModelThinkingLevel(key)] = value
	}
	return Model{ID: entry.ID, Name: entry.Name, Api: entry.API, Provider: entry.Provider, BaseURL: entry.BaseURL, Reasoning: entry.Reasoning, ThinkingLevelMap: thinkingMap, Input: entry.Input, Cost: types.ModelCost{Input: types.JsNumber(*entry.Cost.Input), Output: types.JsNumber(*entry.Cost.Output), CacheRead: types.JsNumber(*entry.Cost.CacheRead), CacheWrite: types.JsNumber(*entry.Cost.CacheWrite)}, ContextWindow: entry.ContextWindow, MaxTokens: entry.MaxTokens, Featured: entry.Featured, Compat: compat}, nil
}

// normalizeCatalogCompat resolves duplicate keys without losing the insertion order
// retained by the reference's serde_json::Map, including in nested objects.
func normalizeCatalogCompat(raw json.RawMessage) (json.RawMessage, error) {
	switch bytes.TrimSpace(raw)[0] {
	case '{':
		var object types.OrderedObject
		if err := json.Unmarshal(raw, &object); err != nil {
			return nil, err
		}
		for _, key := range object.Keys {
			value, err := normalizeCatalogCompat(object.Values[key])
			if err != nil {
				return nil, err
			}
			object.Set(key, value)
		}
		return json.Marshal(object)
	case '[':
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		for i, value := range values {
			normalized, err := normalizeCatalogCompat(value)
			if err != nil {
				return nil, err
			}
			values[i] = normalized
		}
		return json.Marshal(values)
	default:
		return raw, nil
	}
}

func validateCatalogEntry(entry catalogEntry) error {
	if noControlCharsNonempty(entry.ID, 1024) != nil || noControlCharsNonempty(entry.Name, 1024) != nil || bounded(entry.API, 1, 128) != nil || bounded(entry.Provider, 1, 128) != nil || bounded(entry.BaseURL, 0, 2048) != nil {
		return invalidCatalogEntry()
	}
	if len(entry.Input) < 1 || len(entry.Input) > 5 {
		return invalidCatalogEntry()
	}
	for _, input := range entry.Input {
		if input != types.ModelInputText && input != types.ModelInputImage && input != types.ModelInputVideo && input != types.ModelInputAudio && input != types.ModelInputFile {
			return invalidCatalogEntry()
		}
	}
	if entry.Cost == nil || entry.Cost.Input == nil || entry.Cost.Output == nil || entry.Cost.CacheRead == nil || entry.Cost.CacheWrite == nil {
		return invalidCatalogEntry()
	}
	for _, cost := range []*float64{entry.Cost.Input, entry.Cost.Output, entry.Cost.CacheRead, entry.Cost.CacheWrite} {
		if math.IsNaN(*cost) || math.IsInf(*cost, 0) || *cost < 0 || *cost > 1_000_000 {
			return invalidCatalogEntry()
		}
	}
	if entry.ContextWindow < 1 || entry.ContextWindow > 100_000_000 || entry.MaxTokens < 1 || entry.MaxTokens > 100_000_000 {
		return invalidCatalogEntry()
	}
	for key, value := range entry.ThinkingLevelMap {
		switch types.ModelThinkingLevel(key) {
		case types.ThinkingLevelOff, types.ThinkingLevelMinimal, types.ThinkingLevelLow, types.ThinkingLevelMedium, types.ThinkingLevelHigh, types.ThinkingLevelXhigh, types.ThinkingLevelMax:
		default:
			return invalidCatalogEntry()
		}
		if value != nil && bounded(*value, 1, 128) != nil {
			return invalidCatalogEntry()
		}
	}
	return nil
}
func bounded(value string, min, max int) error {
	n := len([]rune(value))
	if n < min || n > max {
		return invalidCatalogEntry()
	}
	return nil
}
func noControlCharsNonempty(value string, max int) error {
	if bounded(value, 1, max) != nil {
		return invalidCatalogEntry()
	}
	for _, r := range value {
		if r <= 0x1f || r >= 0x7f && r <= 0x9f {
			return invalidCatalogEntry()
		}
	}
	return nil
}
func invalidCatalogEntry() error { return fmt.Errorf("Invalid model catalog entry") }
