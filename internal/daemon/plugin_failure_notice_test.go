package daemon

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestPluginFailuresAreLoggedAndShownOncePerPlugin(t *testing.T) {
	dir := t.TempDir()
	pluginDir := filepath.Join(dir, "plugins")
	if err := os.Mkdir(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "broken.py"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(dir, "host")
	script := `#!/bin/sh
while IFS= read -r line; do
  printf '%s\n' '{"result":{"results":[],"errors":["broken.py: ValueError: broken", "other.py: TypeError: bad"]}}'
done
`
	if err := os.WriteFile(host, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	t.Setenv("BEEHIVE_PLUGIN_PYTHON", host)
	faux := `{"responses":["hello"]}`
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, FauxScript: &faux, TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	loop, err := engine.SessionAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	loop.SetMessages([]agent.AgentMessage{{Role: "assistant", Assistant: &agent.AssistantMessage{Timestamp: 100, API: "faux", Provider: "faux", Model: "faux-1", StopReason: agent.StopReasonStop, Usage: agent.Usage{Input: 100, TotalTokens: 100}}}})
	engine.SetAutoCompactionEnabled(true)
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	var notices []string
	emit := func(e EngineEvent) bool {
		if e.Type == "custom_message" {
			notices = append(notices, string(e.Payload))
		}
		return true
	}
	engine.RunAutoCompaction(context.Background(), nil, emit)
	engine.RunAutoCompaction(context.Background(), nil, emit)
	if len(notices) != 2 {
		t.Fatalf("notices = %v, want one per failed plugin", notices)
	}
	for _, name := range []string{"broken.py", "other.py"} {
		if !strings.Contains(strings.Join(notices, " "), name) {
			t.Errorf("missing %s notice: %v", name, notices)
		}
		if strings.Count(logs.String(), name) != 2 {
			t.Errorf("log missing repeated %s errors: %s", name, logs.String())
		}
	}
	if !strings.Contains(strings.Join(notices, " "), "ValueError: broken") {
		t.Errorf("missing error in notices: %v", notices)
	}
}
