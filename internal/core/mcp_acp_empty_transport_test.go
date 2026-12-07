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
