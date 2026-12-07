package core

import "encoding/json"

type McpCatalogEntry struct {
	Server string `json:"server"`
	Label  string `json:"label"`
	URL    string `json:"url"`
}

var BuiltinMcpCatalog = [][3]string{{"linear", "Linear", "https://mcp.linear.app/mcp"}, {"notion", "Notion", "https://mcp.notion.com/mcp"}}

func GetCatalogEntry(server string) (McpCatalogEntry, bool) {
	for _, row := range BuiltinMcpCatalog {
		if row[0] == server {
			return McpCatalogEntry{row[0], row[1], row[2]}, true
		}
	}
	return McpCatalogEntry{}, false
}

type McpServerConfig struct {
	Type              string            `json:"type"`
	URL               string            `json:"url,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	BearerTokenEnvVar *string           `json:"bearerTokenEnvVar,omitempty"`
	OAuth             *bool             `json:"oauth,omitempty"`
	Enabled           *bool             `json:"enabled,omitempty"`
	EnabledTools      []string          `json:"enabledTools,omitempty"`
	DisabledTools     []string          `json:"disabledTools,omitempty"`
	StartupTimeoutMs  *uint64           `json:"startupTimeoutMs,omitempty"`
	CallTimeoutMs     *uint64           `json:"callTimeoutMs,omitempty"`
	ClientID          *string           `json:"clientId,omitempty"`
	CallbackPort      *uint16           `json:"callbackPort,omitempty"`
	ClientSecret      *string           `json:"clientSecret,omitempty"`
	Scopes            *string           `json:"scopes,omitempty"`
	Command           string            `json:"command,omitempty"`
	Args              []string          `json:"args,omitempty"`
	Cwd               *string           `json:"cwd,omitempty"`
	Env               map[string]EnvRef `json:"env,omitempty"`
}
type EnvRef struct {
	Env *string `json:"env,omitempty"`
}

type AcpMcpServerConfig struct {
	Type    string            `json:"type"`
	Name    string            `json:"name"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func (m AcpMcpServerConfig) MarshalJSON() ([]byte, error) {
	type plain AcpMcpServerConfig
	switch m.Type {
	case "stdio":
		args := m.Args
		if args == nil {
			args = []string{}
		}
		env := m.Env
		if env == nil {
			env = map[string]string{}
		}
		return json.Marshal(struct {
			Type    string            `json:"type"`
			Name    string            `json:"name"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Cwd     string            `json:"cwd"`
			Env     map[string]string `json:"env"`
		}{m.Type, m.Name, m.Command, args, m.Cwd, env})
	case "http":
		headers := m.Headers
		if headers == nil {
			headers = map[string]string{}
		}
		return json.Marshal(struct {
			Type    string            `json:"type"`
			Name    string            `json:"name"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}{m.Type, m.Name, m.URL, headers})
	default:
		return json.Marshal(plain(m))
	}
}

func (m AcpMcpServerConfig) ServerName() string { return m.Name }
func (m McpServerConfig) ServerType() string    { return m.Type }
func (m McpServerConfig) IsEnabled() bool       { return m.Enabled == nil || *m.Enabled }
func (m McpServerConfig) MarshalJSON() ([]byte, error) {
	type plain McpServerConfig
	var enabledTools, disabledTools, args *[]string
	var headers *map[string]string
	var env *map[string]EnvRef
	if m.Args != nil {
		args = &m.Args
	}
	if m.Headers != nil {
		headers = &m.Headers
	}
	if m.Env != nil {
		env = &m.Env
	}
	if m.EnabledTools != nil {
		enabledTools = &m.EnabledTools
	}
	if m.DisabledTools != nil {
		disabledTools = &m.DisabledTools
	}
	return json.Marshal(struct {
		plain
		EnabledTools  *[]string          `json:"enabledTools,omitempty"`
		DisabledTools *[]string          `json:"disabledTools,omitempty"`
		Args          *[]string          `json:"args,omitempty"`
		Headers       *map[string]string `json:"headers,omitempty"`
		Env           *map[string]EnvRef `json:"env,omitempty"`
	}{plain: plain(m), EnabledTools: enabledTools, DisabledTools: disabledTools, Args: args, Headers: headers, Env: env})
}
func (m *McpServerConfig) UnmarshalJSON(data []byte) error {
	type plain McpServerConfig
	var v struct {
		plain
		BearerSnake *string `json:"bearer_token_env_var"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*m = McpServerConfig(v.plain)
	if m.BearerTokenEnvVar == nil {
		m.BearerTokenEnvVar = v.BearerSnake
	}
	return nil
}
func ParseMcpServerConfig(data []byte) (McpServerConfig, error) {
	var c McpServerConfig
	e := json.Unmarshal(data, &c)
	return c, e
}
