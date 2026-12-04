package cli

import (
	"net/url"
	"path/filepath"
)

type CliWebHost struct{ CWD, AgentDir string }

func NewCliWebHost(cwd, agentDir string) *CliWebHost { return &CliWebHost{cwd, agentDir} }
func (h *CliWebHost) SettingsPath() string           { return filepath.Join(h.AgentDir, "settings.json") }
func (h *CliWebHost) LoginURL(base, flow string) string {
	u, e := url.Parse(base)
	if e != nil {
		return base
	}
	q := u.Query()
	q.Set("flow", flow)
	u.RawQuery = q.Encode()
	return u.String()
}
