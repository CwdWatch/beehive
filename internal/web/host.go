package web

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
)

// AuthType identifies how a provider stores credentials.
type AuthType string

const (
	AuthOauth  AuthType = "oauth"
	AuthApiKey AuthType = "apiKey"
)

// ProviderRow is one provider shown by the login or logout page.
type ProviderRow struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	AuthType   AuthType `json:"authType"`
	Status     *string  `json:"status"`
	Configured bool     `json:"configured"`
	Available  bool     `json:"available"`
}

// AuthMode selects providers with available login flows or stored credentials.
type AuthMode string

const (
	AuthLogin  AuthMode = "login"
	AuthLogout AuthMode = "logout"
)

// FlowRequest is one credential operation accepted by the browser login flow.
// The tagged wire shape matches the Rust internally-tagged enum.
type FlowRequest struct {
	Kind       string
	Provider   string
	Key        string
	Server     string
	Credential string
}

func (f FlowRequest) MarshalJSON() ([]byte, error) {
	switch f.Kind {
	case "providerKey":
		return json.Marshal(struct {
			Kind     string `json:"kind"`
			Provider string `json:"provider"`
			Key      string `json:"key"`
		}{f.Kind, f.Provider, f.Key})
	case "providerLogin", "providerLogout":
		return json.Marshal(struct {
			Kind     string `json:"kind"`
			Provider string `json:"provider"`
		}{f.Kind, f.Provider})
	case "mcpLogin", "mcpPaste", "mcpLogout":
		return json.Marshal(struct {
			Kind   string `json:"kind"`
			Server string `json:"server"`
		}{f.Kind, f.Server})
	case "mcpKey":
		return json.Marshal(struct {
			Kind       string `json:"kind"`
			Credential string `json:"credential"`
		}{f.Kind, f.Credential})
	default:
		return nil, fmt.Errorf("unknown flow request kind %q", f.Kind)
	}
}
func (f *FlowRequest) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind       string  `json:"kind"`
		Provider   *string `json:"provider"`
		Key        *string `json:"key"`
		Server     *string `json:"server"`
		Credential *string `json:"credential"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	f.Kind = raw.Kind
	switch raw.Kind {
	case "providerKey":
		if raw.Provider == nil || raw.Key == nil {
			return fmt.Errorf("providerKey requires provider and key")
		}
		f.Provider = *raw.Provider
		f.Key = *raw.Key
	case "providerLogin", "providerLogout":
		if raw.Provider == nil {
			return fmt.Errorf("%s requires provider", raw.Kind)
		}
		f.Provider = *raw.Provider
	case "mcpLogin", "mcpPaste", "mcpLogout":
		if raw.Server == nil {
			return fmt.Errorf("%s requires server", raw.Kind)
		}
		f.Server = *raw.Server
	case "mcpKey":
		if raw.Credential == nil {
			return fmt.Errorf("mcpKey requires credential")
		}
		f.Credential = *raw.Credential
	default:
		return fmt.Errorf("unknown flow request kind %q", raw.Kind)
	}
	return nil
}

// FlowOutcome is the tagged result returned when a credential flow ends.
type FlowOutcome struct {
	Kind    string
	Message string
}

func (f FlowOutcome) MarshalJSON() ([]byte, error) {
	switch f.Kind {
	case "status", "error":
		return json.Marshal(struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		}{f.Kind, f.Message})
	case "cancelled":
		return json.Marshal(struct {
			Kind string `json:"kind"`
		}{f.Kind})
	default:
		return nil, fmt.Errorf("unknown flow outcome kind %q", f.Kind)
	}
}
func (f *FlowOutcome) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind    string  `json:"kind"`
		Message *string `json:"message"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	f.Kind = raw.Kind
	switch raw.Kind {
	case "status", "error":
		if raw.Message == nil {
			return fmt.Errorf("%s outcome requires message", raw.Kind)
		}
		f.Message = *raw.Message
	case "cancelled":
		f.Message = ""
	default:
		return fmt.Errorf("unknown flow outcome kind %q", raw.Kind)
	}
	return nil
}

// ShareLinks contains the published secret gist and its preview link.
type ShareLinks struct {
	GistURL    string `json:"gistUrl"`
	PreviewURL string `json:"previewUrl"`
}

// FieldUpdate represents a partial update: retain, clear, or set the existing value.
type FieldUpdate[T any] struct {
	Set   bool
	Clear bool
	Value T
}

func ClearField[T any]() FieldUpdate[T]      { return FieldUpdate[T]{Clear: true} }
func SetField[T any](value T) FieldUpdate[T] { return FieldUpdate[T]{Set: true, Value: value} }

// PromptInput describes the browser prompt field behavior.
type PromptInput struct {
	Masked     bool
	AllowEmpty bool
}

// FlowUI reports progress and lets a running login flow prompt or wait for cancellation.
type FlowUI interface {
	Progress(string)
	Waiting(string)
	AuthURL(string, *string)
	Prompt(context.Context, string, PromptInput) (*string, error)
	Cancelled() bool
	CancelledWait(context.Context) error
}

// GlobalPromptEdit creates a prompt note when ID and Version are absent.
type GlobalPromptEdit struct {
	ID      string  `json:"id"`
	Version *uint64 `json:"version"`
	Title   string  `json:"title"`
	Content string  `json:"content"`
}

// WebHost supplies core-backed provider, credential, harness, policy, model, and gist operations.
// Implementations must not log or echo secret keys or prompt answers.
type WebHost interface {
	ProviderRows(context.Context, AuthMode) []ProviderRow
	RunFlow(context.Context, FlowRequest, FlowUI) FlowOutcome
	HarnessEntries(string) ([]json.RawMessage, error)
	SaveGlobalPrompt(GlobalPromptEdit) (json.RawMessage, error)
	DeleteHarnessEntry(string, json.RawMessage) error
	ChildPolicy(string) (json.RawMessage, error)
	SetChildPolicy(string, FieldUpdate[[]string], FieldUpdate[string]) error
	GlobalModels() (json.RawMessage, error)
	SetGlobalModels([]string) error
	ShareGist(context.Context, *os.File) (ShareLinks, error)
}
