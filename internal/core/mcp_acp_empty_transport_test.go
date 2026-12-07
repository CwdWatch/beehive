package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAcpHostConfigPreservesEmptyTransportValues(t *testing.T) {
	fixtures := []string{
		`{"type":"stdio","name":"fixture","command":"fixture","args":[],"cwd":"/session","env":{},"credentialSource":"acp"}`,
		`{"type":"http","name":"fixture","url":"https://example.invalid/mcp","headers":{},"credentialSource":"acp"}`,
	}
	for _, fixture := range fixtures {
		var config AcpMcpServerConfig
		if err := json.Unmarshal([]byte(fixture), &config); err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		config = AcpMcpServerConfig{}
		if err := json.Unmarshal(wire, &config); err != nil {
			t.Fatal(err)
		}
		manager := NewMCPManager(MCPManagerOptions{})
		if _, err := manager.ReplaceAcpServers([]AcpMcpServerConfig{config}, "owner"); err != nil {
			t.Fatal(err)
		}
		var handlers HostRequestHandlers
		manager.RegisterHostHandlers(&handlers)
		handler, ok := handlers.Get("mcp.config")
		if !ok {
			t.Fatal("mcp.config not registered")
		}
		raw, err := handler(HostRequestPayload{Data: json.RawMessage(`{"server":"fixture"}`)})
		if err != nil {
			t.Fatal(err)
		}
		var got, want map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(fixture), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("config = %s; want %s", raw, fixture)
		}
	}
}

func TestAcpMcpServerConfigMarshalMatchesRustVariants(t *testing.T) {
	fixtures := []struct {
		config AcpMcpServerConfig
		want   string
	}{
		{AcpMcpServerConfig{Type: "stdio", Name: "server", Command: "run", Args: []string{"--flag"}, Cwd: "/session", Env: map[string]string{"KEY": "value"}, URL: "ignored", Headers: map[string]string{"ignored": "value"}}, `{"type":"stdio","name":"server","command":"run","args":["--flag"],"cwd":"/session","env":{"KEY":"value"}}`},
		{AcpMcpServerConfig{Type: "http", Name: "server", URL: "https://example.invalid/mcp", Headers: map[string]string{"Authorization": "token"}, Command: "ignored", Args: []string{"ignored"}, Cwd: "ignored", Env: map[string]string{"ignored": "value"}}, `{"type":"http","name":"server","url":"https://example.invalid/mcp","headers":{"Authorization":"token"}}`},
		{AcpMcpServerConfig{Type: "stdio"}, `{"type":"stdio","name":"","command":"","args":[],"cwd":"","env":{}}`},
		{AcpMcpServerConfig{Type: "http"}, `{"type":"http","name":"","url":"","headers":{}}`},
	}
	for _, fixture := range fixtures {
		got, err := json.Marshal(fixture.config)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != fixture.want {
			t.Errorf("marshal = %s; want %s", got, fixture.want)
		}
	}
}
