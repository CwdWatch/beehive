package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServiceTierReportsPersistenceFailure(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = t.TempDir()
	worker.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store = store
		session.Created = true
	})
	response := worker.HandleSetServiceTier(json.RawMessage(`{"serviceTier":"default"}`))
	if response.Success {
		t.Fatal("service tier swallowed transcript persistence failure")
	}
	if worker.coreSnapshot().ActiveServiceTier != nil {
		t.Fatal("failed tier persistence changed active tier")
	}
}

func TestScopedModelsMutationWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	setCreatedForTest(worker)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleSetScopedModels(json.RawMessage(`{"scopedModels":[]}`)) }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("scoped model mutation bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestSetScopedModelsRejectsNonArrays(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	for _, payload := range []string{`{"scopedModels":null}`, `{"scopedModels":{}}`, `{}`} {
		response := w.HandleSetScopedModels(json.RawMessage(payload))
		if response.Success {
			t.Fatalf("accepted %s", payload)
		}
	}
}

func TestSetScopedModelsRejectsNullThinkingLevel(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	response := w.HandleSetScopedModels(json.RawMessage(`{"scopedModels":[{"model":{"provider":"p","id":"m"},"thinkingLevel":null}]}`))
	if response.Success {
		t.Fatal("accepted null thinking level")
	}
}

func TestSetTransportAcceptsSerdeCachedWireName(t *testing.T) {
	w := NewWorker(WorkerConfig{AgentDir: t.TempDir(), ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.Core.CWD = t.TempDir()
	response := w.HandleSetTransport(json.RawMessage(`{"transport":"websocket_cached"}`))
	if !response.Success {
		t.Fatalf("set transport failed: %v", response.Error)
	}
}

func TestSetModelUsesFreshCatalogForLiveSwitch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	before := `{"providers":{"openai":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"test-key","models":[{"id":"first","name":"First"}]}}}`
	after := `{"providers":{"openai":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"test-key","models":[{"id":"first","name":"First"},{"id":"next","name":"Fresh","contextWindow":12345}]}}}`
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("openai"), Model: new("first")})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	worker.Core.CWD = dir
	setCreatedForTest(worker)
	if err := os.WriteFile(path, []byte(after), 0600); err != nil {
		t.Fatal(err)
	}
	response := worker.HandleSetModel(json.RawMessage(`{"provider":"openai","modelId":"next"}`))
	if !response.Success {
		t.Fatal(responseError(response))
	}
	model, err := engine.ResolveModel()
	if err != nil || model.ID != "next" || model.Name != "Fresh" || model.ContextWindow != 12345 {
		t.Fatalf("resolved model = %+v, %v", model, err)
	}
}

func TestCycleScopedModelDoesNotPersistItsPinnedThinkingSeparately(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"models.json":   `{"providers":{"openai":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"test-key","models":[{"id":"first","name":"First","reasoning":true},{"id":"next","name":"Next","reasoning":true}]}}}`,
		"settings.json": `{"defaultThinkingLevel":"low"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("openai"), Model: new("first"), Thinking: new("low")})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	worker.Core.CWD = dir
	worker.Core.Store = NewSessionFile(dir, nil, 0)
	worker.Core.ScopedModels = []json.RawMessage{
		json.RawMessage(`{"model":{"provider":"openai","id":"first"}}`),
		json.RawMessage(`{"model":{"provider":"openai","id":"next"},"thinkingLevel":"high"}`),
	}
	setCreatedForTest(worker)
	response := worker.HandleCycleModel(json.RawMessage(`{}`))
	if !response.Success {
		t.Fatal(responseError(response))
	}
	var reply struct {
		Data struct {
			Model         struct{ ID string }
			ThinkingLevel string
		}
	}
	if err := json.Unmarshal(marshalDaemonResponse(response), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Data.Model.ID != "next" || reply.Data.ThinkingLevel != "high" {
		t.Fatalf("unexpected cycle response: %+v", reply.Data)
	}
	rows := worker.Core.Store.Entries
	if len(rows) != 1 || rows[0].Type != "model_change" {
		t.Fatalf("cycle persisted extra rows: %+v", rows)
	}
	body, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct{ DefaultModel, DefaultThinkingLevel string }
	if err := json.Unmarshal(body, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.DefaultModel != "next" || settings.DefaultThinkingLevel != "low" {
		t.Fatalf("unwanted default changes: %s", body)
	}
}

func TestCycleThinkingLevelReturnsJSONLevel(t *testing.T) {
	dir := t.TempDir()
	models := `{"providers":{"openai":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"test-key","models":[{"id":"reasoner","name":"Reasoner","reasoning":true}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("openai"), Model: new("reasoner"), Thinking: new("low")})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	worker.Core.CWD = dir
	setCreatedForTest(worker)
	response := worker.HandleCycleThinkingLevel()
	if !response.Success {
		t.Fatal(responseError(response))
	}
	var reply struct{ Data struct{ Level string } }
	if err := json.Unmarshal(marshalDaemonResponse(response), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Data.Level == "" || reply.Data.Level != engine.EffectiveThinkingLevel() {
		t.Fatalf("cycle returned the wrong level: %+v", reply)
	}
}

func TestCycleModelOnUnsupportedEngineFails(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	response := w.HandleCycleModel(json.RawMessage(`{}`))
	if response.Success {
		t.Fatal("expected unsupported engine to reject model cycling")
	}
}

func TestCycleModelIndexUsesFirstCandidateWhenCurrentIsMissing(t *testing.T) {
	if got := cycleModelIndex(0, 3, "forward"); got != 1 {
		t.Fatalf("forward index = %d, want 1", got)
	}
	if got := cycleModelIndex(0, 3, "backward"); got != 2 {
		t.Fatalf("backward index = %d, want 2", got)
	}
}

func TestSetServiceTierReportsEffectiveTier(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "active"}, nil)
	w.Core.CWD = dir
	setCreatedForTest(w)
	w.Core.Store = NewSessionFile(dir, nil, 0)
	for _, tc := range []struct{ requested, effective string }{{"default", "default"}, {"flex", "default"}, {"priority", "default"}, {"default", "default"}} {
		response := w.HandleSetServiceTier(json.RawMessage(`{"serviceTier":"` + tc.requested + `"}`))
		if !response.Success {
			t.Fatal(responseError(response))
		}
		var reply struct{ Data struct{ ServiceTier string } }
		if err := json.Unmarshal(marshalDaemonResponse(response), &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Data.ServiceTier != tc.effective || *w.Core.ServiceTier != tc.requested || *w.Core.ActiveServiceTier != tc.effective {
			t.Fatalf("requested %s: response=%+v preference=%v active=%v", tc.requested, reply.Data, *w.Core.ServiceTier, *w.Core.ActiveServiceTier)
		}
	}
}

func TestSetServiceTierRejectsInvalidTier(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	response := w.HandleSetServiceTier(json.RawMessage(`{"serviceTier":"bogus"}`))
	if response.Success {
		t.Fatal("accepted invalid service tier")
	}
}
