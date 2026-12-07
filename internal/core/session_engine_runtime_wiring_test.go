package core

import (
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"weak"
)

func TestModelInfoRequestsSeeCoherentModelDuringRebind(t *testing.T) {
	boundary := NewTurnBoundaryRequests()
	first := ModelInfo{ID: "one", Provider: "first"}
	second := ModelInfo{ID: "two", Provider: "second"}
	boundary.Bind(TurnBoundaryRuntime{ModelInfo: first})
	var handlers HostRequestHandlers
	boundary.RegisterModelInfoHandler(&handlers, first)
	handler, ok := handlers.Get("model.info")
	if !ok {
		t.Fatal("missing model.info handler")
	}
	start := make(chan struct{})
	var requests sync.WaitGroup
	for range 4 {
		requests.Go(func() {
			<-start
			for range 100 {
				got, err := handler(HostRequestPayload{})
				if err != nil || (string(got) != `{"id":"one","input":null,"provider":"first"}` && string(got) != `{"id":"two","input":null,"provider":"second"}`) {
					t.Errorf("model.info returned inconsistent facts: %s (%v)", got, err)
					return
				}
			}
		})
	}
	close(start)
	for range 100 {
		boundary.RebindModelFacts(second, nil)
		boundary.RebindModelFacts(first, nil)
	}
	requests.Wait()
}

func TestModelInfoHandlerDoesNotRetainBoundary(t *testing.T) {
	var handlers HostRequestHandlers
	fallback := ModelInfo{ID: "fallback", Provider: "original"}
	ref := func() weak.Pointer[TurnBoundaryRequests] {
		boundary := NewTurnBoundaryRequests()
		boundary.Bind(TurnBoundaryRuntime{ModelInfo: ModelInfo{ID: "live", Provider: "current"}})
		boundary.RegisterModelInfoHandler(&handlers, fallback)
		handler, _ := handlers.Get("model.info")
		got, err := handler(HostRequestPayload{})
		if err != nil || string(got) != `{"id":"live","input":null,"provider":"current"}` {
			t.Fatalf("live model.info = %s (%v)", got, err)
		}
		return weak.Make(boundary)
	}()
	runtime.GC()
	if ref.Value() != nil {
		t.Fatal("model.info handler retained the session boundary")
	}
	handler, _ := handlers.Get("model.info")
	got, err := handler(HostRequestPayload{})
	if err != nil || string(got) != `{"id":"fallback","input":null,"provider":"original"}` {
		t.Fatalf("dropped model.info = %s (%v)", got, err)
	}
}

func TestKernelProvisionerEnvironmentScopesSessionPaths(t *testing.T) {
	agentDir := t.TempDir()
	artifactDir := filepath.Join(t.TempDir(), "session-123")
	provisioner := NewIpythonKernelProvisioner(KernelProvisionerOptions{
		AgentDir:           agentDir,
		SessionArtifactDir: &artifactDir,
		WebsearchEnv:       map[string]string{"OPENAI_API_KEY": "resolved"},
	})
	for key, want := range map[string]string{
		"BEEHIVE_CODING_AGENT_DIR": agentDir,
		"RLM_SESSION_ID":           "session-123",
		"RLM_SESSION_DIR":          artifactDir,
		"RLM_HARNESS_STATE_DIR":    filepath.Join(artifactDir, HARNESS_STATE_DIR_NAME),
		"OPENAI_API_KEY":           "resolved",
	} {
		if got := provisioner.options.Env[key]; got != want {
			t.Errorf("environment %s = %q, want %q", key, got, want)
		}
	}

	unsaved := NewIpythonKernelProvisioner(KernelProvisionerOptions{AgentDir: agentDir})
	if got := unsaved.options.Env["RLM_SESSION_ID"]; got != "" {
		t.Fatalf("unsaved session RLM_SESSION_ID = %q, want empty", got)
	}
	if _, ok := unsaved.options.Env["RLM_SESSION_DIR"]; ok {
		t.Fatal("unsaved session must not inherit an RLM_SESSION_DIR")
	}
}

func TestWebsearchEnvUsesStoredKeyOnlyWhenNeeded(t *testing.T) {
	t.Setenv("SERPER_API_KEY", "")
	skills := []Skill{{Name: "websearch"}}
	credential := &AuthCredential{Type: "api_key", Key: "stored-key"}
	env := websearchEnv(skills, WebSearchProviderSerper, credential)
	if got := env["BEEHIVE_WEBSEARCH_PROVIDER"]; got != WebSearchProviderSerper.ID() {
		t.Fatalf("provider = %q, want %q", got, WebSearchProviderSerper.ID())
	}
	if got := env["SERPER_API_KEY"]; got != "stored-key" {
		t.Fatalf("stored API key = %q, want stored-key", got)
	}

	t.Setenv("SERPER_API_KEY", "ambient-key")
	env = websearchEnv(skills, WebSearchProviderSerper, credential)
	if _, ok := env["SERPER_API_KEY"]; ok {
		t.Fatal("stored API key must not override a nonblank ambient key")
	}

	env = websearchEnv(skills, WebSearchProviderChatGPT, credential)
	if len(env) != 1 || env["BEEHIVE_WEBSEARCH_PROVIDER"] != WebSearchProviderChatGPT.ID() {
		t.Fatalf("host-owned provider env = %#v, want only provider", env)
	}

	if env = websearchEnv(nil, WebSearchProviderSerper, credential); len(env) != 0 {
		t.Fatalf("env without websearch skill = %#v, want empty", env)
	}
}

func TestKernelProvisionerPreservesBootstrapResultHandler(t *testing.T) {
	want := KernelBootstrapStats{Cold: true, Outcome: KernelBootstrapReady, DurationMS: 17}
	var got KernelBootstrapStats
	provisioner := NewIpythonKernelProvisioner(KernelProvisionerOptions{
		OnBootstrapResult: func(stats KernelBootstrapStats) { got = stats },
	})
	if provisioner.options.OnBootstrapResult == nil {
		t.Fatal("bootstrap result handler was not passed to the kernel provisioner")
	}
	provisioner.options.OnBootstrapResult(want)
	if got != want {
		t.Fatalf("bootstrap result = %#v, want %#v", got, want)
	}
}
