package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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

var builtinMCP = map[string]bool{"linear": true, "notion": true}

func validMCPName(s string) bool {
	if len(s) < 1 || len(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
				return false
			}
		} else if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
func validEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
				return false
			}
		} else if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
func normalizeMCPURL(s string) (string, error) {
	u, e := url.Parse(s)
	if e != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("Invalid MCP URL: %s", s)
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.User != nil {
		return "", fmt.Errorf("MCP URL must be an http(s) URL without embedded credentials.")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}
func mcpSettings() (types.OrderedObject, string, error) {
	p := filepath.Join(GetAgentDir(), "settings.json")
	m := types.NewOrderedObject()
	b, e := os.ReadFile(p)
	if e == nil {
		if json.Unmarshal(b, &m) != nil || types.ValidateSerdeJSONNumbers(b) != nil {
			return m, p, fmt.Errorf("invalid settings file: %s", p)
		}
	} else if !os.IsNotExist(e) {
		return m, p, e
	}
	return m, p, nil
}
func loadMCPServers(m types.OrderedObject) (types.OrderedObject, error) {
	out := types.NewOrderedObject()
	if b := m.Values["mcpServers"]; len(b) > 0 && string(b) != "null" {
		if e := json.Unmarshal(b, &out); e != nil {
			return out, fmt.Errorf("the mcpServers setting must be a JSON object")
		}
	}
	return out, nil
}

// validMCPServerListings mirrors the typed settings decode used by the Rust
// read-only commands: one malformed server makes the whole listing empty.
func validMCPServerListings(servers map[string]json.RawMessage) bool {
	for _, raw := range servers {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return false
		}
		var kind string
		if json.Unmarshal(fields["type"], &kind) != nil {
			return false
		}
		required := "url"
		switch kind {
		case "http":
			var config struct {
				Bearer *string `json:"bearerTokenEnvVar"`
				OAuth  bool    `json:"oauth"`
			}
			if json.Unmarshal(raw, &config) != nil || string(fields["oauth"]) == "null" {
				return false
			}
		case "stdio":
			required = "command"
			var config struct {
				Args *[]*string `json:"args"`
				Cwd  *string    `json:"cwd"`
				Env  *map[string]struct {
					Env *string `json:"env"`
				} `json:"env"`
			}
			if json.Unmarshal(raw, &config) != nil {
				return false
			}
			if config.Args != nil {
				for _, arg := range *config.Args {
					if arg == nil {
						return false
					}
				}
			}
			if config.Env != nil {
				for _, ref := range *config.Env {
					if ref.Env == nil {
						return false
					}
				}
			}
		default:
			return false
		}
		var value *string
		if json.Unmarshal(fields[required], &value) != nil || value == nil {
			return false
		}
	}
	return true
}

func saveMCPSettings(m types.OrderedObject, p string) error {
	for _, key := range m.Keys {
		value, err := types.NormalizeSerdeJSONValue(m.Values[key])
		if err != nil {
			return err
		}
		m.Values[key] = value
	}
	b, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	b = types.LiteralSerdeJSONEscapes(b)
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(p), ".settings-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if _, e = tmp.Write(b); e != nil {
		_ = tmp.Close()
		return e
	}
	if e = tmp.Sync(); e != nil {
		_ = tmp.Close()
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	return os.Rename(tmp.Name(), p)
}
func dropMCPCredentials(name string) error {
	if builtinMCP[name] {
		return nil
	}
	b := core.NewFileAuthStorageBackend(filepath.Join(GetAgentDir(), "auth.json"))
	return b.WithLock(func(cur *string) (*string, error) {
		a := map[string]json.RawMessage{}
		if cur != nil {
			if e := json.Unmarshal([]byte(*cur), &a); e != nil {
				return nil, e
			}
		}
		if _, ok := a["mcp:"+name]; !ok {
			return nil, nil
		}
		delete(a, "mcp:"+name)
		x, e := json.MarshalIndent(a, "", "  ")
		if e != nil {
			return nil, e
		}
		s := string(x)
		return &s, nil
	})
}
func RunMCPManagementCommand(args []string) int {
	if len(args) > 0 && (args[0] == "add" || args[0] == "remove") {
		storage := core.NewFileSettingsStorage("", GetAgentDir())
		status := 1
		err := storage.WithLock(core.SettingsScopeGlobal, func(*string) *string {
			status = runMCPManagementCommand(args)
			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			return 1
		}
		return status
	}
	return runMCPManagementCommand(args)
}

func runMCPManagementCommand(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Error: Usage: mcp <add|list|get|remove>.")
		return 1
	}
	readOnly := args[0] == "list" || args[0] == "get"
	m, p, e := mcpSettings()
	if e != nil && !readOnly {
		fmt.Fprintln(os.Stderr, "Error:", e)
		return 1
	}
	servers, e := loadMCPServers(m)
	if e != nil && !readOnly {
		fmt.Fprintln(os.Stderr, "Error:", e)
		return 1
	}
	if readOnly && (e != nil || !validMCPServerListings(servers.Values)) {
		servers = types.NewOrderedObject()
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "Error: Usage: mcp list")
			return 1
		}
		keys := make([]string, 0, len(servers.Values))
		for k := range servers.Values {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) == 0 {
			fmt.Println("No user-configured MCP servers.")
			return 0
		}
		for _, k := range keys {
			var v struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(servers.Values[k], &v)
			fmt.Printf("%s: %s\n", k, v.Type)
		}
		return 0
	case "get":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "Error: Usage: mcp get <name>")
			return 1
		}
		if !validMCPName(args[1]) {
			fmt.Fprintln(os.Stderr, "Error: MCP server names must be 1-64 letters, numbers, underscores, or hyphens and start with a letter or number.")
			return 1
		}
		b, ok := servers.Values[args[1]]
		if !ok {
			fmt.Fprintf(os.Stderr, "Error: MCP server %q was not found.\n", args[1])
			return 1
		}
		var v struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(b, &v)
		fmt.Printf("%s: %s\n", args[1], v.Type)
		return 0
	case "remove":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "Error: Usage: mcp remove <name>")
			return 1
		}
		if !validMCPName(args[1]) {
			fmt.Fprintln(os.Stderr, "Error: MCP server names must be 1-64 letters, numbers, underscores, or hyphens and start with a letter or number.")
			return 1
		}
		if _, ok := servers.Values[args[1]]; !ok {
			fmt.Fprintf(os.Stderr, "Error: MCP server %q was not found.\n", args[1])
			return 1
		}
		delete(servers.Values, args[1])
		// serde_json::Map::remove swaps the last entry into the removed slot.
		for i, key := range servers.Keys {
			if key == args[1] {
				servers.Keys[i] = servers.Keys[len(servers.Keys)-1]
				servers.Keys = servers.Keys[:len(servers.Keys)-1]
				break
			}
		}
		b, _ := json.Marshal(servers)
		m.Set("mcpServers", b)
		if e = saveMCPSettings(m, p); e == nil {
			e = dropMCPCredentials(args[1])
		}
		if e != nil {
			fmt.Fprintln(os.Stderr, "Error:", e)
			return 1
		}
		fmt.Printf("Removed MCP server %q.\n", args[1])
		return 0
	case "add":
		return addMCP(args[1:], servers, m, p)
	default:
		fmt.Fprintln(os.Stderr, "Error: Usage: mcp <add|list|get|remove>.")
		return 1
	}
}
func addMCP(args []string, servers types.OrderedObject, m types.OrderedObject, p string) int {
	fail := func(e string) int { fmt.Fprintln(os.Stderr, "Error:", e); return 1 }
	if len(args) < 1 || !validMCPName(args[0]) {
		return fail("MCP server names must be 1-64 letters, numbers, underscores, or hyphens and start with a letter or number.")
	}
	name := args[0]
	if builtinMCP[name] {
		return fail(fmt.Sprintf("MCP server name %q is reserved for a built-in integration.", name))
	}
	force := false
	var address, token, cwd string
	oauth := false
	env := map[string]map[string]string{}
	separator := -1
	for i, a := range args {
		if a == "--" {
			separator = i
			break
		}
	}
	end := len(args)
	if separator >= 0 {
		end = separator
	}
	seen := map[string]bool{}
	for i := 1; i < end; i++ {
		a := args[i]
		if seen[a] && a != "--env" {
			return fail("Duplicate MCP add option: " + a)
		}
		seen[a] = true
		switch a {
		case "--oauth":
			oauth = true
		case "--force":
			force = true
		case "--url", "--bearer-token-env-var", "--cwd", "--env":
			i++
			if i >= end || args[i] == "" {
				return fail(a + " requires a value.")
			}
			v := args[i]
			switch a {
			case "--url":
				address = v
			case "--bearer-token-env-var":
				if !validEnvName(v) {
					return fail(a + " requires an environment variable name.")
				}
				token = v
			case "--cwd":
				cwd = v
			case "--env":
				parts := strings.SplitN(v, "=", 2)
				if len(parts) != 2 || !validEnvName(parts[0]) || !validEnvName(parts[1]) {
					return fail("--env must use CHILD=SOURCE, where both sides are environment variable names.")
				}
				if _, ok := env[parts[0]]; ok {
					return fail("Duplicate child environment variable: " + parts[0])
				}
				env[parts[0]] = map[string]string{"env": parts[1]}
			default:
			}
		default:
			return fail("Unknown MCP add option: " + a)
		}
	}
	_, replaced := servers.Values[name]
	if replaced && !force {
		return fail(fmt.Sprintf("MCP server %q already exists. Use --force to replace it.", name))
	}
	var value any
	if separator >= 0 {
		if address != "" || token != "" || oauth {
			return fail("Stdio MCP servers cannot use HTTP options.")
		}
		if separator+1 >= len(args) || strings.TrimSpace(args[separator+1]) == "" {
			return fail("A command is required after --.")
		}
		value = MCPStdioConfig{Type: "stdio", Command: args[separator+1], Args: args[separator+2:], Cwd: cwd, Env: env}
	} else {
		if cwd != "" || len(env) > 0 {
			return fail("--cwd and --env require a stdio command after --.")
		}
		if address == "" {
			return fail("Use --url <url> for HTTP or -- <command> [args...] for stdio.")
		}
		if token != "" && oauth {
			return fail("--oauth and --bearer-token-env-var cannot be combined.")
		}
		var e error
		address, e = normalizeMCPURL(address)
		if e != nil {
			return fail(e.Error())
		}
		value = MCPHTTPConfig{Type: "http", URL: address, BearerTokenEnvVar: token, OAuth: oauth}
	}
	raw, e := json.Marshal(value)
	if e != nil {
		return fail(e.Error())
	}
	servers.Set(name, raw)
	encoded, _ := json.Marshal(servers)
	m.Set("mcpServers", encoded)
	if e = saveMCPSettings(m, p); e == nil {
		e = dropMCPCredentials(name)
	}
	if e != nil {
		return fail(e.Error())
	}
	verb := "Added"
	if replaced {
		verb = "Replaced"
	}
	fmt.Printf("%s MCP server %q.\n", verb, name)
	return 0
}
