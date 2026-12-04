package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// SaveSubscriptionCredential persists a provider OAuth token in the agent auth store.
func SaveSubscriptionCredential(agentDir, provider, token string) error {
	path := filepath.Join(agentDir, "auth.json")
	m := map[string]json.RawMessage{}
	b, e := os.ReadFile(path)
	if e == nil {
		_ = json.Unmarshal(b, &m)
	}
	var p map[string]string
	_ = json.Unmarshal(m["subscriptions"], &p)
	if p == nil {
		p = map[string]string{}
	}
	p[provider] = token
	x, e := json.Marshal(p)
	if e != nil {
		return e
	}
	m["subscriptions"] = x
	b, e = json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(agentDir, 0700); e != nil {
		return e
	}
	return os.WriteFile(path, b, 0600)
}
