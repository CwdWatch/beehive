package core

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// decodePluginListing enforces the required, non-null fields of the host's listing schema.
func decodePluginListing(data []byte, listing *pluginListingWire) error {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return err
	}
	var models, errors []json.RawMessage
	if err := pluginField(root, "models", &models); err != nil {
		return err
	}
	if err := pluginField(root, "errors", &errors); err != nil {
		return err
	}
	var decoded pluginListingWire
	for _, raw := range models {
		var model map[string]json.RawMessage
		if err := json.Unmarshal(raw, &model); err != nil {
			return err
		}
		var value listedPluginModel
		var input []json.RawMessage
		for key, dst := range map[string]any{"id": &value.ID, "name": &value.Name, "contextWindow": &value.ContextWindow, "maxTokens": &value.MaxTokens, "reasoning": &value.Reasoning} {
			if err := pluginField(model, key, dst); err != nil {
				return err
			}
		}
		if err := pluginField(model, "input", &input); err != nil {
			return err
		}
		for _, item := range input {
			if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
				return fmt.Errorf("null input kind")
			}
			var str string
			if err := json.Unmarshal(item, &str); err != nil {
				return err
			}
			value.Input = append(value.Input, str)
		}
		decoded.Models = append(decoded.Models, value)
	}
	for _, raw := range errors {
		var entry map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entry); err != nil {
			return err
		}
		var value struct {
			Plugin  string `json:"plugin"`
			Message string `json:"message"`
		}
		if err := pluginField(entry, "plugin", &value.Plugin); err != nil {
			return err
		}
		if err := pluginField(entry, "message", &value.Message); err != nil {
			return err
		}
		decoded.Errors = append(decoded.Errors, value)
	}
	*listing = decoded
	return nil
}

func pluginField(object map[string]json.RawMessage, key string, dst any) error {
	raw, ok := object[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("missing or null field %q", key)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("field %q: %w", key, err)
	}
	return nil
}
