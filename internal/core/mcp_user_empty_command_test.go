package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestHostConfigUserStdioEmptyCommand(t *testing.T) {
	config, err := ParseMcpServerConfig([]byte(`{"type":"stdio","command":""}`))
	if err != nil {
		t.Fatal(err)
	}
	manager := NewMCPManager(MCPManagerOptions{GetUserServers: func() map[string]McpServerConfig {
		return map[string]McpServerConfig{"fixture": config}
	}})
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
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"type": "stdio", "command": ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("config = %s; want %#v", raw, want)
	}
}
