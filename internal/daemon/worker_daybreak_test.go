package daemon

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type blockedCodexCatalog struct {
	started, release chan struct{}
	once             sync.Once
}

func (b *blockedCodexCatalog) RoundTrip(request *http.Request) (*http.Response, error) {
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
	case <-request.Context().Done():
		return nil, request.Context().Err()
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"models":[{"slug":"fixture","available_access_programs":{"cyber":["daybreak_blue"]}}]}`)), Request: request}, nil
}

func TestGetStateDoesNotWaitForCodexCatalog(t *testing.T) {
	transport := &blockedCodexCatalog{started: make(chan struct{}), release: make(chan struct{})}
	oldClient := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: transport}
	defer func() { http.DefaultClient = oldClient }()
	claims := fmt.Sprintf(`{"https://api.openai.com/auth":{"chatgpt_account_id":%q}}`, t.TempDir())
	token := "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"
	model := types.Model{ID: "fixture", Provider: "openai-codex", Api: ai.APIOpenAICodexResponses, ContextWindow: 1000}
	dir := t.TempDir()
	initialProvider, initialModel := "nonexistent-provider", "nonexistent-model"
	engine, err := NewAgentSessionEngine(AgentEngineConfig{Provider: &initialProvider, Model: &initialModel, APIKey: &token, AgentDir: dir, CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	if flight := engine.daybreakFlight.Load(); flight != nil {
		<-flight.done
	}
	engine.modelSelection.Configure(EngineModelSelection{Provider: &model.Provider, Model: &model.ID})
	auth := core.NewAuthStorage(nil, nil)
	engine.requestAuthMu.Lock()
	engine.requestAuth = auth
	engine.requestAuthMu.Unlock()
	engine.modelRegistryMu.Lock()
	engine.modelRegistry = core.NewModelRegistryWithAuth([]types.Model{model}, auth)
	engine.modelRegistryMu.Unlock()
	engine.liveModelMu.Lock()
	engine.providerTargetModel = &model
	engine.liveModelMu.Unlock()
	engine.invalidateDaybreak()
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
	setCreatedForTest(w)
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleGetState() }()
	select {
	case <-transport.started:
	case <-time.After(5 * time.Second):
		close(transport.release)
		<-done
		t.Fatal("catalog fetch did not start")
	}
	blocked := false
	var response DaemonResponse
	select {
	case response = <-done:
	case <-time.After(2 * time.Second):
		blocked = true
	}
	flight := engine.daybreakFlight.Load()
	close(transport.release)
	if blocked {
		response = <-done
	}
	if flight != nil {
		<-flight.done
	}
	if blocked {
		t.Fatal("get_state waited for catalog fetch")
	}
	if !response.Success {
		t.Fatal(response.Error)
	}
	if !engine.PublishedDaybreakBlue() {
		t.Fatal("completed catalog refresh was not published")
	}
	other := model
	other.Api = "other"
	engine.SetProviderTargetModel(&other)
	if engine.PublishedDaybreakBlue() {
		t.Fatal("model change retained the previous Daybreak result")
	}
	if flight := engine.daybreakFlight.Load(); flight != nil {
		<-flight.done
	}
	if engine.PublishedDaybreakBlue() {
		t.Fatal("model change published an incorrect Daybreak result")
	}
}
