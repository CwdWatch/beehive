package core

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

// RegisterHostHandlers registers the MCP credential and catalog-inventory host APIs.
func (m *MCPManager) RegisterHostHandlers(handlers *HostRequestHandlers) {
	m.registerCredentialHandlers(handlers)
	m.registerInventoryHandlers(handlers)
}

func (m *MCPManager) registerCredentialHandlers(handlers *HostRequestHandlers) {
	if handlers == nil {
		return
	}
	handlers.Register("mcp.refresh", func(payload HostRequestPayload) (json.RawMessage, error) {
		data := hostRequestObject(payload.Data)
		server := hostRequestString(data, "server")
		if server == "" {
			return nil, fmt.Errorf("mcp.refresh requires a server")
		}
		if _, ok := m.GetAcpServerMap()[server]; ok {
			return nil, fmt.Errorf("ACP MCP server %s does not use host OAuth", server)
		}
		m.authStorage.Reload()
		if m.authStorage.GetAPIKey(McpProviderID(server)) == nil {
			return nil, fmt.Errorf("Could not refresh credentials for %s", server)
		}
		m.reportUsage("refresh", server)
		return hostJSON(map[string]any{})
	})
	handlers.Register("mcp.config", func(payload HostRequestPayload) (json.RawMessage, error) {
		data := hostRequestObject(payload.Data)
		server := hostRequestString(data, "server")
		if server == "" {
			return nil, fmt.Errorf("mcp.config requires a server")
		}
		if acp, ok := m.GetAcpServerMap()[server]; ok {
			config, err := marshalMcpConfig(acp, "acp")
			if err != nil {
				return nil, err
			}
			m.reportUsage("config", server)
			return config, nil
		}
		integration, ok := m.integrations[server]
		if !ok {
			return hostJSON(map[string]any{})
		}
		if !integration.UserDeclared {
			if integration.BlockedReason != nil {
				return hostJSON(map[string]any{})
			}
			source := ""
			if integration.StaticTokenEligible {
				source = "static-token"
			}
			raw, err := marshalMcpConfig(integration.Config, source)
			if err != nil {
				return nil, err
			}
			m.reportUsage("config", server)
			return raw, nil
		}
		if _, builtin := GetCatalogEntry(server); builtin {
			return hostJSON(map[string]any{})
		}
		return marshalMcpConfig(integration.Config, "")
	})
	if m.beginLogin != nil {
		handlers.Register("mcp.begin_login", func(payload HostRequestPayload) (json.RawMessage, error) {
			server := hostRequestString(hostRequestObject(payload.Data), "server")
			if server == "" {
				return nil, fmt.Errorf("mcp.begin_login requires a server")
			}
			if err := m.beginLogin(server); err != nil {
				return nil, err
			}
			return hostJSON(map[string]any{})
		})
	}
}

func (m *MCPManager) registerInventoryHandlers(handlers *HostRequestHandlers) {
	if handlers == nil {
		return
	}
	handlers.Register("mcp.list_plugins", func(payload HostRequestPayload) (json.RawMessage, error) {
		data := hostRequestObject(payload.Data)
		var status *string
		if raw, ok := data["connectionStatus"]; ok {
			value, valid := hostRequestStringValue(raw)
			if !valid {
				return nil, fmt.Errorf("mcp.list_plugins connectionStatus must be a string")
			}
			if !validMcpConnectionStatus(value) {
				return nil, fmt.Errorf("mcp.list_plugins received an unknown connectionStatus: %s", value)
			}
			status = &value
		}
		limit, err := boundedMcpLimit(data["limit"], 50, 200)
		if err != nil {
			return nil, err
		}
		cursor := 0
		if raw, ok := data["cursor"]; ok {
			value, valid := hostRequestStringValue(raw)
			if !valid {
				return nil, fmt.Errorf("mcp.list_plugins received an invalid cursor")
			}
			cursor, err = DecodePluginCursor(&value)
			if err != nil {
				return nil, err
			}
		}
		views := m.ServiceCatalogViews()
		if status != nil {
			views = FilterPluginViewsByStatus(views, *status)
		}
		plugins, next := PagePluginViews(views, cursor, limit)
		return hostJSON(map[string]any{"plugins": plugins, "nextCursor": next})
	})
	handlers.Register("mcp.search_plugins", func(payload HostRequestPayload) (json.RawMessage, error) {
		data := hostRequestObject(payload.Data)
		query := strings.TrimSpace(hostRequestString(data, "query"))
		if query == "" {
			return nil, fmt.Errorf("mcp.search_plugins requires a non-empty query")
		}
		limit, err := boundedMcpLimit(data["limit"], 10, 50)
		if err != nil {
			return nil, err
		}
		plugins := SearchPluginViews(m.ServiceCatalogViews(), query, limit)
		return hostJSON(map[string]any{"plugins": plugins, "nextCursor": nil})
	})
	handlers.Register("mcp.list_connections", func(HostRequestPayload) (json.RawMessage, error) {
		connections := m.ServiceCatalogConnectionViews(m.GetAcpServers())
		return hostJSON(map[string]any{"connections": connections})
	})
}

func marshalMcpConfig(config any, source string) (json.RawMessage, error) {
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if user, ok := config.(McpServerConfig); ok {
		if user.Type == "stdio" {
			object["command"], err = json.Marshal(user.Command)
			if err != nil {
				return nil, err
			}
			if user.Args != nil && len(user.Args) == 0 {
				object["args"] = json.RawMessage(`[]`)
			}
			if user.Env != nil && len(user.Env) == 0 {
				object["env"] = json.RawMessage(`{}`)
			}
		} else if user.Type == "http" && user.Headers != nil && len(user.Headers) == 0 {
			object["headers"] = json.RawMessage(`{}`)
		}
	}
	if source != "" {
		value, err := json.Marshal(source)
		if err != nil {
			return nil, err
		}
		object["credentialSource"] = value
	}
	// Match the tagged Rust enum's top-level field order before adding the source marker.
	var keys []string
	switch c := config.(type) {
	case McpServerConfig:
		switch c.Type {
		case "stdio":
			keys = []string{"type", "command", "args", "cwd", "env", "enabled", "enabledTools", "disabledTools", "startupTimeoutMs", "callTimeoutMs"}
		case "http":
			keys = []string{"type", "url", "headers", "bearerTokenEnvVar", "oauth", "enabled", "enabledTools", "disabledTools", "startupTimeoutMs", "callTimeoutMs", "clientId", "callbackPort", "clientSecret", "scopes"}
		}
	case AcpMcpServerConfig:
		switch c.Type {
		case "stdio":
			keys = []string{"type", "name", "command", "args", "cwd", "env"}
		case "http":
			keys = []string{"type", "name", "url", "headers"}
		}
	}
	if len(keys) == 0 {
		return json.Marshal(object)
	}
	ordered := types.NewOrderedObject()
	for _, key := range keys {
		if value, ok := object[key]; ok {
			ordered.Set(key, value)
			delete(object, key)
		}
	}
	var extras []string
	for key := range object {
		if key != "credentialSource" {
			extras = append(extras, key)
		}
	}
	sort.Strings(extras)
	for _, key := range extras {
		ordered.Set(key, object[key])
	}
	if value, ok := object["credentialSource"]; ok {
		ordered.Set("credentialSource", value)
	}
	return json.Marshal(ordered)
}

func hostRequestObject(data json.RawMessage) map[string]json.RawMessage {
	var object map[string]json.RawMessage
	if len(data) == 0 || string(data) == "null" {
		return map[string]json.RawMessage{}
	}
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return map[string]json.RawMessage{}
	}
	return object
}

func hostRequestString(data map[string]json.RawMessage, key string) string {
	var value string
	if json.Unmarshal(data[key], &value) != nil {
		return ""
	}
	return value
}

func hostJSON(value any) (json.RawMessage, error) {
	return json.Marshal(value)
}

func hostRequestStringValue(raw json.RawMessage) (string, bool) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	stringValue, ok := value.(string)
	return stringValue, ok
}

func validMcpConnectionStatus(status string) bool {
	switch status {
	case "connected", "pending", "not_connected", "setup_required", "disabled", "error":
		return true
	default:
		return false
	}
}

func boundedMcpLimit(raw json.RawMessage, defaultLimit, maxLimit int) (int, error) {
	if len(raw) == 0 {
		return defaultLimit, nil
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return 0, fmt.Errorf("mcp host request limit must be a positive integer")
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, fmt.Errorf("mcp host request limit must be a positive integer")
	}
	if integer, err := strconv.ParseUint(string(number), 10, 64); err == nil {
		if integer == 0 {
			return 0, fmt.Errorf("mcp host request limit must be a positive integer")
		}
		if integer > uint64(maxLimit) {
			return maxLimit, nil
		}
		return int(integer), nil
	}
	float, err := strconv.ParseFloat(string(number), 64)
	if err != nil || math.IsNaN(float) || math.IsInf(float, 0) || float < 1 || math.Trunc(float) != float {
		return 0, fmt.Errorf("mcp host request limit must be a positive integer")
	}
	if float >= float64(maxLimit) {
		return maxLimit, nil
	}
	return int(float), nil
}
