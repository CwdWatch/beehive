package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type MCPHTTPConfig struct {
	Type              string `json:"type"`
	URL               string `json:"url"`
	BearerTokenEnvVar string `json:"bearerTokenEnvVar,omitempty"`
	OAuth             bool   `json:"oauth,omitempty"`
}
type MCPStdioConfig struct {
	Type    string                       `json:"type"`
	Command string                       `json:"command"`
	Args    []string                     `json:"args,omitempty"`
	Cwd     string                       `json:"cwd,omitempty"`
	Env     map[string]map[string]string `json:"env,omitempty"`
}

func mcpSettings() (map[string]json.RawMessage, string, error) {
	path := filepath.Join(GetAgentDir(), "settings.json")
	m := map[string]json.RawMessage{}
	b, e := os.ReadFile(path)
	if e == nil {
		if json.Unmarshal(b, &m) != nil {
			return nil, path, fmt.Errorf("invalid settings file: %s", path)
		}
	} else if !os.IsNotExist(e) {
		return nil, path, e
	}
	return m, path, nil
}
func RunMCPManagementCommand(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: beehive mcp <add|list|get|remove>")
		return 2
	}
	m, path, e := mcpSettings()
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	raw := m["mcpServers"]
	servers := map[string]json.RawMessage{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &servers)
	}
	switch args[0] {
	case "list":
		for name, v := range servers {
			var x map[string]any
			_ = json.Unmarshal(v, &x)
			fmt.Printf("%s\t%s\n", name, x["type"])
		}
		return 0
	case "get":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "mcp get requires a name")
			return 2
		}
		if v, ok := servers[args[1]]; ok {
			var out any
			_ = json.Unmarshal(v, &out)
			b, _ := json.MarshalIndent(out, "", "  ")
			fmt.Println(string(b))
			return 0
		}
		fmt.Fprintln(os.Stderr, "Unknown MCP server:", args[1])
		return 1
	case "remove":
		if len(args) < 2 {
			return 2
		}
		delete(servers, args[1])
	case "add":
		return addMCP(args, servers, m, path)
	default:
		fmt.Fprintln(os.Stderr, "Unknown mcp command:", args[0])
		return 2
	}
	b, _ := json.Marshal(servers)
	m["mcpServers"] = b
	out, _ := json.MarshalIndent(m, "", "  ")
	if e = os.MkdirAll(filepath.Dir(path), 0700); e == nil {
		e = os.WriteFile(path, out, 0600)
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	return 0
}
func addMCP(args []string, servers map[string]json.RawMessage, m map[string]json.RawMessage, path string) int {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "mcp add requires a name")
		return 2
	}
	name := args[1]
	if name == "" || len(name) > 64 || !((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z') || (name[0] >= '0' && name[0] <= '9')) {
		fmt.Fprintln(os.Stderr, "Invalid MCP server name")
		return 2
	}
	if _, ok := servers[name]; ok {
		fmt.Fprintln(os.Stderr, "MCP server already exists:", name)
		return 1
	}
	var url, token string
	oauth := false
	var cmd string
	var rest []string
	for i := 2; i < len(args); i++ {
		switch args[i] {
		case "--url":
			i++
			if i < len(args) {
				url = args[i]
			}
		case "--bearer-token-env-var":
			i++
			if i < len(args) {
				token = args[i]
			}
		case "--oauth":
			oauth = true
		case "--":
			if i+1 < len(args) {
				cmd = args[i+1]
				rest = args[i+2:]
			}
			i = len(args)
		}
	}
	var value any
	if url != "" {
		value = MCPHTTPConfig{"http", url, token, oauth}
	} else if cmd != "" {
		value = MCPStdioConfig{Type: "stdio", Command: cmd, Args: rest}
	} else {
		fmt.Fprintln(os.Stderr, "mcp add requires --url or -- command")
		return 2
	}
	b, _ := json.Marshal(value)
	servers[name] = b
	encoded, _ := json.Marshal(servers)
	m["mcpServers"] = encoded
	out, _ := json.MarshalIndent(m, "", "  ")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e == nil {
		e = os.WriteFile(path, out, 0600)
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	fmt.Println("Added MCP server", strings.TrimSpace(name))
	return 0
}
