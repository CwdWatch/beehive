package daemon

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

const acpMCPNameMax = 64

func AcpMCPServerNameMatches(name string, max int) bool {
	if len(name) == 0 || max <= 0 {
		return false
	}
	runes := []rune(name)
	if len(runes) > max {
		return false
	}
	for i, r := range runes {
		if i == 0 {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				return false
			}
		} else if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
func AcpMCPValidHeaderName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r > 127 || !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return false
		}
	}
	return true
}
func AcpMCPValidHeaderValue(s string) bool {
	for _, r := range s {
		if !(r == '\t' || r >= ' ' && r <= '~' || r >= 0x80) {
			return false
		}
	}
	return true
}
func AcpMCPNormalizeURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid MCP URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("MCP URL must be an absolute HTTP(S) URL")
	}
	return u.String(), nil
}

type acpMcpWireServer struct {
	name, kind, command, url string
	args                     []string
	env, headers             []pair
}
type pair struct{ name, value string }

func acpPairList(obj map[string]any, key string) ([]pair, bool) {
	raw, ok := obj[key].([]any)
	if !ok {
		return nil, false
	}
	out := make([]pair, 0, len(raw))
	for _, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		name, a := entry["name"].(string)
		value, b := entry["value"].(string)
		if !a || !b {
			return nil, false
		}
		out = append(out, pair{name, value})
	}
	return out, true
}
func acpStringList(obj map[string]any, key string) ([]string, bool) {
	raw, ok := obj[key].([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}
func acpParseMcpWire(raw any) (acpMcpWireServer, bool) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return acpMcpWireServer{}, false
	}
	name, ok := obj["name"].(string)
	if !ok {
		return acpMcpWireServer{}, false
	}
	kind, _ := obj["type"].(string)
	if kind == "http" || kind == "sse" {
		url, ok := obj["url"].(string)
		if !ok {
			return acpMcpWireServer{}, false
		}
		headers, ok := acpPairList(obj, "headers")
		if !ok {
			return acpMcpWireServer{}, false
		}
		return acpMcpWireServer{name: name, kind: kind, url: url, headers: headers}, true
	}
	if kind == "acp" {
		if _, ok := obj["serverId"].(string); !ok {
			return acpMcpWireServer{}, false
		}
		return acpMcpWireServer{name: name, kind: kind}, true
	}
	command, ok := obj["command"].(string)
	if !ok {
		return acpMcpWireServer{}, false
	}
	args, ok := acpStringList(obj, "args")
	if !ok {
		return acpMcpWireServer{}, false
	}
	env, ok := acpPairList(obj, "env")
	if !ok {
		return acpMcpWireServer{}, false
	}
	return acpMcpWireServer{name: name, kind: "stdio", command: command, args: args, env: env}, true
}
func acpMcpEntries(server, label string, values []pair) (map[string]string, error) {
	out := map[string]string{}
	seen := map[string]bool{}
	for _, entry := range values {
		if entry.name == "" {
			return nil, fmt.Errorf("MCP server %s has an empty %s name", server, label)
		}
		key := entry.name
		if label == "header" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return nil, fmt.Errorf("MCP server %s has duplicate %s %s", server, label, entry.name)
		}
		if label == "header" {
			if !AcpMCPValidHeaderName(entry.name) || !AcpMCPValidHeaderValue(entry.value) {
				return nil, fmt.Errorf("MCP server %s has an invalid HTTP header", server)
			}
		} else if strings.ContainsAny(entry.name, "=\x00") || strings.ContainsRune(entry.value, 0) {
			return nil, fmt.Errorf("MCP server %s has an invalid environment entry", server)
		}
		seen[key] = true
		out[entry.name] = entry.value
	}
	return out, nil
}

// ResolveAcpMcpServers validates ACP MCP wire entries; malformed union members are skipped.
func ResolveAcpMcpServers(servers []any, cwd string) ([]core.AcpMcpServerConfig, error) {
	names := map[string]bool{}
	resolved := []core.AcpMcpServerConfig{}
	for _, raw := range servers {
		parsed, ok := acpParseMcpWire(raw)
		if !ok {
			continue
		}
		if !AcpMCPServerNameMatches(parsed.name, 64) {
			return nil, fmt.Errorf("MCP server names must start with an alphanumeric character and contain at most 64 alphanumeric, underscore, or hyphen characters")
		}
		if names[parsed.name] {
			return nil, fmt.Errorf("duplicate MCP server name: %s", parsed.name)
		}
		names[parsed.name] = true
		switch parsed.kind {
		case "sse", "acp":
			return nil, fmt.Errorf("MCP server %s uses unsupported %s transport", parsed.name, parsed.kind)
		case "stdio":
			if parsed.command == "" {
				return nil, fmt.Errorf("MCP server %s has no stdio command", parsed.name)
			}
			if strings.ContainsRune(parsed.command, 0) {
				return nil, fmt.Errorf("MCP server %s has an invalid stdio command", parsed.name)
			}
			for _, arg := range parsed.args {
				if strings.ContainsRune(arg, 0) {
					return nil, fmt.Errorf("MCP server %s has an invalid stdio command", parsed.name)
				}
			}
			env, err := acpMcpEntries(parsed.name, "environment", parsed.env)
			if err != nil {
				return nil, err
			}
			resolved = append(resolved, core.AcpMcpServerConfig{Type: "stdio", Name: parsed.name, Command: parsed.command, Args: parsed.args, Cwd: cwd, Env: env})
		case "http":
			if err := validateAcpHttpURL(parsed.name, parsed.url); err != nil {
				return nil, err
			}
			headers, err := acpMcpEntries(parsed.name, "header", parsed.headers)
			if err != nil {
				return nil, err
			}
			scheme, rest, _ := strings.Cut(parsed.url, ":")
			resolved = append(resolved, core.AcpMcpServerConfig{Type: "http", Name: parsed.name, URL: strings.ToLower(scheme) + ":" + rest, Headers: headers})
		}
	}
	return resolved, nil
}
func validateAcpHttpURL(server, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("MCP server %s has an invalid HTTP URL", server)
	}
	if (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") || u.User != nil {
		return fmt.Errorf("MCP server %s must use an HTTP(S) URL without embedded credentials", server)
	}
	return nil
}
func AcpMcpToolNamesFromConfigs(servers []core.AcpMcpServerConfig) ([]string, error) {
	names := make([]string, 0, len(servers)*2)
	seen := map[string]bool{}
	for _, server := range servers {
		name := server.Name
		if !AcpMCPServerNameMatches(name, 48) {
			return nil, fmt.Errorf("Invalid ACP MCP server name: %s", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("Duplicate ACP MCP server: %s", name)
		}
		seen[name] = true
		names = append(names, "mcp_list_tools_"+name, "mcp_call_"+name)
	}
	return names, nil
}

type AcpMCPServerIdentity interface{ Name() string }

func AcpMCPToolNames(servers []AcpMCPServerIdentity) ([]string, error) {
	names := make([]string, 0, 2*len(servers))
	seen := map[string]bool{}
	for _, server := range servers {
		name := server.Name()
		if !AcpMCPServerNameMatches(name, 48) {
			return nil, fmt.Errorf("Invalid ACP MCP server name: %s", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("Duplicate ACP MCP server: %s", name)
		}
		seen[name] = true
		names = append(names, "mcp_list_tools_"+name, "mcp_call_"+name)
	}
	return names, nil
}
