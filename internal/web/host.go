package web

import (
	"context"
	"encoding/json"
	"os"
)

type AuthType string

const (
	AuthOauth  AuthType = "oauth"
	AuthApiKey AuthType = "apiKey"
)

type ProviderRow struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	AuthType   AuthType `json:"authType"`
	Status     *string  `json:"status,omitempty"`
	Configured bool     `json:"configured"`
	Available  bool     `json:"available"`
}
type AuthMode string

const (
	AuthLogin  AuthMode = "login"
	AuthLogout AuthMode = "logout"
)

type FlowRequest struct {
	Kind       string `json:"kind"`
	Provider   string `json:"provider,omitempty"`
	Key        string `json:"key,omitempty"`
	Server     string `json:"server,omitempty"`
	Credential string `json:"credential,omitempty"`
}
type FlowOutcome struct {
	Kind    string `json:"kind"`
	Message string `json:"message,omitempty"`
}
type ShareLinks struct {
	GistURL    string `json:"gistUrl"`
	PreviewURL string `json:"previewUrl"`
}
type FieldUpdate[T any] struct {
	Set   bool
	Clear bool
	Value T
}
type PromptInput struct {
	Masked     bool
	AllowEmpty bool
}
type FlowUI interface {
	Progress(string)
	Waiting(string)
	AuthURL(string, *string)
	Prompt(context.Context, string, PromptInput) (*string, error)
	Cancelled() bool
}
type WebHost interface {
	ProviderRows(context.Context, AuthMode) ([]ProviderRow, error)
	RunFlow(context.Context, FlowRequest, FlowUI) FlowOutcome
	HarnessEntries(string) ([]json.RawMessage, error)
	DeleteHarnessEntry(string, json.RawMessage) error
	ChildPolicy(string) (json.RawMessage, error)
	SetChildPolicy(string, FieldUpdate[[]string], FieldUpdate[string]) error
	GlobalModels() (json.RawMessage, error)
	SetGlobalModels([]string) error
	ShareGist(context.Context, *os.File) (ShareLinks, error)
}
