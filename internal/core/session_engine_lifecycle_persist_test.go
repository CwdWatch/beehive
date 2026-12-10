package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestLifecycleFailurePersistsReadableAssistant(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := Persisted(dir, dir)
	model := agent.Model{ID: "fixture", API: "fixture", Provider: "fixture"}
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}})
	session := NewAgentSession(loop, store, nil)
	defer session.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const failure = "agent loop stream function is nil"
	if err := loop.Prompt(ctx, agent.AgentPromptInput{Text: new("hello")}); err == nil || err.Error() != failure {
		t.Fatalf("prompt error = %v, want %q", err, failure)
	}
	if err := store.FlushNow(); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, store.SessionFile())
	for _, row := range reopened.retainedEntries() {
		if row.Type != "message" {
			continue
		}
		var message types.Message
		if err := json.Unmarshal(row.Fields.Values["message"], &message); err != nil {
			t.Fatalf("decode saved message: %v", err)
		}
		if message.Assistant == nil {
			continue
		}
		diagnostics := message.Assistant.Diagnostics
		if len(diagnostics) != 1 || diagnostics[0].Type != "agent_lifecycle_failure" || diagnostics[0].Error == nil || diagnostics[0].Error.Message != failure {
			t.Fatalf("unexpected saved diagnostics: %+v", diagnostics)
		}
		return
	}
	t.Fatal("saved assistant failure missing")
}

func TestReopenLegacyLifecycleFailureKeepsHistory(t *testing.T) {
	const fixture = `{"type":"session","id":"legacy","version":3,"cwd":"/work","timestamp":"2026-01-01T00:00:00Z"}
{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"before","timestamp":1}}
{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","content":[],"api":"openai-completions","provider":"openai","model":"example","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"error","errorMessage":"old failure","timestamp":2,"diagnostics":[{"type":"agent_lifecycle_failure","timestamp":2,"error":"old failure"}]}}
{"type":"message","id":"u2","parentId":"a1","message":{"role":"user","content":"after","timestamp":3}}
`
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store, err := TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(fixture), "\n")
	if err := store.Create(context.Background(), "legacy", lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), "legacy", lines[1:]...); err != nil {
		t.Fatal(err)
	}
	messages := OpenSession("/work", dir, "legacy").ActiveContext().Messages
	if len(messages) != 3 || messages[0].Role != "user" || messages[1].Role != "assistant" || messages[2].Role != "user" {
		t.Fatalf("unexpected reopened history: %+v", messages)
	}
	var failure types.Message
	if err := json.Unmarshal(messages[1].Raw, &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Assistant == nil || len(failure.Assistant.Diagnostics) != 1 || failure.Assistant.Diagnostics[0].Error == nil || failure.Assistant.Diagnostics[0].Error.Message != "old failure" {
		t.Fatalf("unexpected reopened assistant: %s", messages[1].Raw)
	}
	saved, _, err := store.Lines(context.Background(), "legacy", 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(saved, "\n") != strings.Join(lines[1:], "\n") {
		t.Fatal("reopening rewrote the legacy transcript")
	}
}
