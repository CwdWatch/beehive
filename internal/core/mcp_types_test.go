package core

import (
	"encoding/json"
	"testing"
)

func TestMcpServerConfigWireVariants(t *testing.T) {
	var c McpServerConfig
	if err := json.Unmarshal([]byte(`{"type":"http","url":"https://example.test/mcp","bearer_token_env_var":"TOKEN","enabled":false}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.ServerType() != "http" || c.BearerTokenEnvVar == nil || *c.BearerTokenEnvVar != "TOKEN" || c.IsEnabled() {
		t.Fatalf("config=%+v", c)
	}
	var e EnvRef
	if err := json.Unmarshal([]byte(`{"env":"PATH"}`), &e); err != nil || e.Env == nil || *e.Env != "PATH" {
		t.Fatalf("env=%+v err=%v", e, err)
	}
}
