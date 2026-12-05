package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

func TestRPCExportSessionUsesEditedSystemPrompt(t *testing.T) {
	dir := t.TempDir()
	manager := core.NewSessionManager(dir)
	manager.SetSessionFile(filepath.Join(dir, "session.jsonl"), nil)
	segments, err := core.OpenSessionPrompt(core.SystemPromptBreakdown{Assembled: "base prompt"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := segments.Edit(core.PromptSegmentEdit{Kind: "add", Name: "rpc_export", Body: "edited prompt"}); err != nil {
		t.Fatal(err)
	}
	stalePrompt := "stale engine prompt"
	instance := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{SystemPrompt: &stalePrompt}})
	engine := &core.SessionEngine{
		Session:      &core.AgentSession{Agent: instance, Session: manager, PromptSegments: segments},
		SystemPrompt: stalePrompt,
	}
	outputPath := filepath.Join(dir, "export.html")
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	response, handled := rpcExportSession(context.Background(), &RPCState{Session: session}, RPCCommand{
		ID: "export", HasID: true, Command: "export_session", Payload: map[string]any{"outputPath": outputPath},
	})
	if !handled {
		t.Fatal("export_session was not handled")
	}
	if response["success"] != true {
		t.Fatalf("export failed: %#v", response)
	}
	data, ok := response["data"].(map[string]any)
	if !ok {
		t.Fatalf("export response data = %#v", response["data"])
	}
	path, ok := data["path"].(string)
	if !ok {
		t.Fatalf("export path = %#v", data["path"])
	}
	htmlBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const marker = `<script id="session-data" type="application/json">`
	html := string(htmlBytes)
	start := strings.Index(html, marker)
	if start < 0 {
		t.Fatal("session data block missing from export")
	}
	start += len(marker)
	end := strings.Index(html[start:], "</script>")
	if end < 0 {
		t.Fatal("session data block was not closed")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(html[start : start+end]))
	if err != nil {
		t.Fatal(err)
	}
	var exported core.SessionExportData
	if err := json.Unmarshal(raw, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.SystemPrompt == nil || *exported.SystemPrompt != "edited prompt" {
		t.Fatalf("exported system prompt = %v, want edited prompt", exported.SystemPrompt)
	}
}
