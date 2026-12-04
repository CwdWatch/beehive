package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type TerminalMcpAuth struct{ AgentDir string }

func NewTerminalMcpAuth(agentDir string) *TerminalMcpAuth { return &TerminalMcpAuth{agentDir} }
func (a *TerminalMcpAuth) SetCredential(server, credential string) error {
	path := filepath.Join(a.AgentDir, "auth.json")
	m := map[string]json.RawMessage{}
	b, e := os.ReadFile(path)
	if e == nil {
		_ = json.Unmarshal(b, &m)
	}
	var slots map[string]string
	if x := m["mcp"]; len(x) > 0 {
		_ = json.Unmarshal(x, &slots)
	}
	if slots == nil {
		slots = map[string]string{}
	}
	slots[server] = credential
	x, e := json.Marshal(slots)
	if e != nil {
		return e
	}
	m["mcp"] = x
	b, e = json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(a.AgentDir, 0700); e != nil {
		return e
	}
	return os.WriteFile(path, b, 0600)
}
func (a *TerminalMcpAuth) Logout(server string) error {
	path := filepath.Join(a.AgentDir, "auth.json")
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	m := map[string]json.RawMessage{}
	if e = json.Unmarshal(b, &m); e != nil {
		return e
	}
	var slots map[string]string
	_ = json.Unmarshal(m["mcp"], &slots)
	delete(slots, server)
	x, _ := json.Marshal(slots)
	m["mcp"] = x
	b, e = json.MarshalIndent(m, "", "  ")
	if e != nil {
		return fmt.Errorf("encode auth: %w", e)
	}
	return os.WriteFile(path, b, 0600)
}
