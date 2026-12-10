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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	manager := core.NewSessionManager(dir)
	path := "export-test"
	const header = `{"type":"session","version":3,"id":"export-test","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/fixture"}`
	const message = `{"type":"message","id":"row","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"hello"}}`
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), path, header); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), path, message); err != nil {
		t.Fatal(err)
	}
	manager.SetSessionFile(path, nil)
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
	outputPath := "export.html"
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
	exportedPath, ok := data["path"].(string)
	if !ok {
		t.Fatalf("export path = %#v", data["path"])
	}
	if want := filepath.Join(dir, outputPath); exportedPath != want {
		t.Fatalf("export path = %q, want session cwd path %q", exportedPath, want)
	}
	htmlBytes, err := os.ReadFile(exportedPath)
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
	if string(exported.Header) != header || len(exported.Entries) != 1 || string(exported.Entries[0]) != message {
		t.Fatalf("unexpected export header or entries: %s", raw)
	}
	if exported.SystemPrompt == nil || *exported.SystemPrompt != "edited prompt" {
		t.Fatalf("exported system prompt = %v, want edited prompt", exported.SystemPrompt)
	}

	// Sessions without prompt segments still export the engine's base prompt.
	engine.Session.PromptSegments = nil
	response, _ = rpcExportSession(context.Background(), &RPCState{Session: session}, RPCCommand{
		Command: "export_html", Payload: map[string]any{"outputPath": outputPath},
	})
	if response["success"] != true {
		t.Fatalf("export failed: %#v", response)
	}
	htmlBytes, err = os.ReadFile(exportedPath)
	if err != nil {
		t.Fatal(err)
	}
	html = string(htmlBytes)
	start = strings.Index(html, marker) + len(marker)
	end = strings.Index(html[start:], "</script>")
	raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(html[start : start+end]))
	if err != nil {
		t.Fatal(err)
	}
	exported = core.SessionExportData{}
	if err := json.Unmarshal(raw, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.SystemPrompt == nil || *exported.SystemPrompt != stalePrompt {
		t.Fatalf("exported system prompt = %v, want %q", exported.SystemPrompt, stalePrompt)
	}
}
