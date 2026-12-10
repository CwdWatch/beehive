//go:build unix

package core

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestFailedSessionAssemblyDisposesPrewarmingKernel(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "sessions", "session.jsonl")
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store, err := TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Database().Exec(`INSERT INTO session_prompt_segments (session_id, edits) VALUES (?, ?)`, "session", "invalid json"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("BEEHIVE_KERNEL_PYTHON", filepath.Join(dir, "missing-python"))
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		gate := KernelReadyGate(func() <-chan struct{} { close(entered); <-release; return nil })
		model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", BaseURL: "http://localhost", ContextWindow: 1000, MaxTokens: 100}
		provider := agent.NewScriptedProvider(model)
		stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
			return provider.Stream(ctx, m, l, o)
		}
		prewarm := true
		result := make(chan error, 1)
		go func() {
			_, err := CreateSession(context.Background(), &SessionEngineConfig{CWD: dir, AgentDir: dir, Model: &model, StreamFn: stream, ConversationLogPath: &log, PrewarmIpythonKernel: &prewarm, KernelReadyGate: &gate})
			result <- err
		}()
		<-entered
		synctest.Wait()
		var assemblyErr error
		select {
		case assemblyErr = <-result:
			t.Error("assembly returned before its prewarm settled")
		default:
		}
		close(release)
		if assemblyErr == nil {
			assemblyErr = <-result
		}
		if assemblyErr == nil {
			t.Error("expected prompt assembly failure")
		}
	})
}
