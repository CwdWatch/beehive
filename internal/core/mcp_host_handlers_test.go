package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestBoundedMcpLimit(t *testing.T) {
	tests := []struct {
		name                   string
		value                  string
		defaultLimit, maxLimit int
		want                   int
		wantErr                bool
	}{
		{name: "default", defaultLimit: 50, maxLimit: 200, want: 50},
		{name: "integer", value: "7", defaultLimit: 50, maxLimit: 200, want: 7},
		{name: "integral float", value: "7.0", defaultLimit: 50, maxLimit: 200, want: 7},
		{name: "clamped", value: "201", defaultLimit: 50, maxLimit: 200, want: 200},
		{name: "too large float", value: "1e100", defaultLimit: 50, maxLimit: 200, want: 200},
		{name: "zero", value: "0", defaultLimit: 50, maxLimit: 200, wantErr: true},
		{name: "fraction", value: "1.5", defaultLimit: 50, maxLimit: 200, wantErr: true},
		{name: "negative", value: "-1", defaultLimit: 50, maxLimit: 200, wantErr: true},
		{name: "string", value: `"5"`, defaultLimit: 50, maxLimit: 200, wantErr: true},
		{name: "null", value: "null", defaultLimit: 50, maxLimit: 200, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var raw json.RawMessage
			if test.value != "" {
				raw = json.RawMessage(test.value)
			}
			want, err := boundedMcpLimit(raw, test.defaultLimit, test.maxLimit)
			if (err != nil) != test.wantErr {
				t.Fatalf("boundedMcpLimit() error = %v, wantErr %t", err, test.wantErr)
			}
			if err == nil && want != test.want {
				t.Fatalf("boundedMcpLimit() = %d, want %d", want, test.want)
			}
		})
	}
}

func TestHostRequestStringValueRejectsNull(t *testing.T) {
	value, ok := hostRequestStringValue(json.RawMessage(`null`))
	if ok || value != "" {
		t.Fatalf("hostRequestStringValue(null) = %q, %t", value, ok)
	}
}

func TestHostConfigPreservesEmptyToolAllowlist(t *testing.T) {
	config, err := ParseMcpServerConfig([]byte(`{"type":"stdio","command":"fixture","enabledTools":[]}`))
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
	var result map[string]json.RawMessage
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if string(result["enabledTools"]) != "[]" {
		t.Fatalf("config = %s; empty allowlist must reach the runtime", raw)
	}
}

func TestHostConfigPreservesEmptyTransportValues(t *testing.T) {
	fixtures := []string{
		`{"type":"stdio","command":"fixture","args":[],"env":{}}`,
		`{"type":"http","url":"https://example.invalid/mcp","headers":{}}`,
	}
	for _, fixture := range fixtures {
		config, err := ParseMcpServerConfig([]byte(fixture))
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

func TestDisabledUserServerInventoryAndConfig(t *testing.T) {
	disabled := false
	manager := NewMCPManager(MCPManagerOptions{GetUserServers: func() map[string]McpServerConfig {
		return map[string]McpServerConfig{"fixture": {Type: "stdio", Command: "fixture", Enabled: &disabled}}
	}})
	found := false
	for _, row := range manager.ConnectionRoster() {
		if row.Server == "fixture" {
			found = true
			if row.Connected || row.Generic {
				t.Fatalf("disabled roster row = %+v", row)
			}
		}
	}
	if !found {
		t.Fatal("disabled server missing from roster")
	}
	for _, view := range manager.ServiceCatalogConnectionViews(nil) {
		if view.ConnectionID == "fixture" {
			t.Fatalf("unexpected connection view = %+v", view)
		}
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
	var config McpServerConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if config.IsEnabled() {
		t.Fatalf("disabled config = %s", raw)
	}
}

func TestHostConfigFieldOrder(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		acp               bool
	}{
		{"stdio", `{"type":"stdio","command":"python3","args":["server.py"],"enabled":true}`, `{"type":"stdio","command":"python3","args":["server.py"],"enabled":true}`, false},
		{"http", `{"type":"http","url":"https://example.test/mcp","headers":{"Accept":"application/json"},"enabled":true}`, `{"type":"http","url":"https://example.test/mcp","headers":{"Accept":"application/json"},"enabled":true}`, false},
		{"acp", `{"type":"stdio","name":"fixture","command":"python3","args":[],"cwd":"/work","env":{}}`, `{"type":"stdio","name":"fixture","command":"python3","args":[],"cwd":"/work","env":{},"credentialSource":"acp"}`, true},
		{"acp-http", `{"type":"http","name":"fixture","url":"https://example.test/mcp","headers":{}}`, `{"type":"http","name":"fixture","url":"https://example.test/mcp","headers":{},"credentialSource":"acp"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := NewMCPManager(MCPManagerOptions{})
			if tc.acp {
				var config AcpMcpServerConfig
				if err := json.Unmarshal([]byte(tc.input), &config); err != nil {
					t.Fatal(err)
				}
				manager.SetAcpServers(map[string]AcpMcpServerConfig{"fixture": config})
			} else {
				config, err := ParseMcpServerConfig([]byte(tc.input))
				if err != nil {
					t.Fatal(err)
				}
				manager = NewMCPManager(MCPManagerOptions{GetUserServers: func() map[string]McpServerConfig { return map[string]McpServerConfig{"fixture": config} }})
			}
			var handlers HostRequestHandlers
			manager.RegisterHostHandlers(&handlers)
			handler, ok := handlers.Get("mcp.config")
			if !ok {
				t.Fatal("missing handler")
			}
			raw, err := handler(HostRequestPayload{Data: json.RawMessage(`{"server":"fixture"}`)})
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tc.want {
				t.Fatalf("got %s; want %s", raw, tc.want)
			}
		})
	}
}
