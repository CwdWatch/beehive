package daemon

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

const acpMCPNameMax = 64

func AcpMCPServerNameMatches(name string, max int) bool {
	if len(name) == 0 || len(name) > max {
		return false
	}
	for i, r := range name {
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
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return false
		}
	}
	return true
}
func AcpMCPValidHeaderValue(s string) bool {
	for _, r := range s {
		if r == '\r' || r == '\n' || r == 0 {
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
