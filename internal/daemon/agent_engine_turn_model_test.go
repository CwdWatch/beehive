package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRetryDelayCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RetryDelay(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("RetryDelay error = %v, want context.Canceled", err)
	}
}

func TestClassifyTurnAttemptPreservesFailureAssistant(t *testing.T) {
	message := "partial"
	got := ClassifyTurnAttempt(TurnAttemptResult{Message: message, Err: errors.New("provider failed")})
	if got.Kind != AgentTurnFailed || got.Err != "provider failed" || got.Assistant != message {
		t.Fatalf("classification = %#v", got)
	}
}

func TestClassifyTurnAttemptUsesAssistantStopReason(t *testing.T) {
	errorText := "provider rejected the request"
	message := agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: &errorText}
	got := ClassifyTurnAttempt(TurnAttemptResult{Message: message})
	want := TurnResult{Kind: AgentTurnFailed, Err: errorText, Assistant: message}
	if got.Kind != want.Kind || got.Err != want.Err || !reflect.DeepEqual(got.Assistant, want.Assistant) {
		t.Fatalf("classification = %#v, want %#v", got, want)
	}
	aborted := agent.AssistantMessage{StopReason: agent.StopReasonAborted}
	if got := ClassifyTurnAttempt(TurnAttemptResult{Message: &aborted}); got.Kind != AgentTurnAborted {
		t.Fatalf("aborted classification = %#v", got)
	}
}

func TestResolveModelTurnCandidatesFiltersByAllowlistAndPreservesConfiguredOrder(t *testing.T) {
	models := []types.Model{
		{ID: "same", Provider: "current"},
		{ID: "same", Provider: "backup-a"},
		{ID: "same", Provider: "backup-b"},
		{ID: "different", Provider: "backup-c"},
	}
	registry := core.NewModelRegistry(models, []string{"current", "backup-a", "backup-b", "backup-c"})
	allowlist := DaemonAllowlist{Kind: AllowlistSelected, Values: []string{"backup-b/same"}}
	got := resolveModelTurnCandidates(models[0], registry, allowlist, nil)
	if len(got) != 1 || got[0].Provider != "backup-b" || got[0].ID != "same" {
		t.Fatalf("derived candidates = %#v", got)
	}
	configured := []types.Model{{Provider: "backup-a", ID: "same"}, {Provider: "backup-b", ID: "same"}}
	got = resolveModelTurnCandidates(models[0], registry, allowlist, configured)
	if !reflect.DeepEqual(got, configured) {
		t.Fatalf("explicit candidate chain = %#v, want %#v", got, configured)
	}
}

func TestPluginEpisodeKeepsProviderRouteThroughOverflow(t *testing.T) {
	t.Run("before admission", func(t *testing.T) { checkPluginEpisodeOverflow(t, true) })
	t.Run("after admission", func(t *testing.T) { checkPluginEpisodeOverflow(t, false) })
}

func checkPluginEpisodeOverflow(t *testing.T, priorOverflow bool) {
	t.Helper()
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 && !priorOverflow {
			http.Error(w, "prompt is too long", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"retry":{"enabled":false,"failover":{"enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new(PluginProvider), Model: new("router"), APIKey: new("fixture")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		engine.Close()
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
			handles.Session.Provisioner.KillAndWait()
		}
	}()
	target := types.Model{Provider: "openai", ID: "resolved", Name: "Resolved", Api: "openai-completions", BaseURL: provider.URL + "/v1", Input: []types.ModelInput{"text"}, ContextWindow: 100000, MaxTokens: 1000}
	router := target
	router.Provider, router.ID, router.BaseURL = PluginProvider, "router", "http://127.0.0.1:9/v1"
	engine.SetModelRegistry(core.NewModelRegistryWithAuth([]types.Model{router, target}, engine.requestAuthStore()))
	engine.SetAutoCompactionEnabled(true)
	var compactionModel string
	var callsAtCompaction int32 = -1
	engine.BindSessionOperations(nil, func(_ context.Context, request CompactionRequest) (CompactionOutcome, error) {
		callsAtCompaction = calls.Load()
		if request.Model != nil {
			compactionModel = request.Model.ID
		}
		return CompactionOutcome{Kind: "compacted", Run: &CompactionRun{
			Result: json.RawMessage(`{"summary":"shortened","tokensBefore":20}`),
			Entry:  json.RawMessage(`{"type":"compaction","summary":"shortened"}`),
		}}, nil
	}, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wantCalls, wantCallsAtCompaction := int32(2), int32(1)
	if priorOverflow {
		wantCalls, wantCallsAtCompaction = 1, 0
		if err := engine.EnsureCoreSessionAsync(ctx, router); err != nil {
			t.Fatal(err)
		}
		engine.BuiltHandles().TurnAgent.SetMessages([]agent.AgentMessage{{Assistant: &agent.AssistantMessage{
			Provider: target.Provider, Model: target.ID, StopReason: agent.StopReasonError, ErrorMessage: new("prompt is too long"), Timestamp: time.Now().UnixMilli(),
		}}})
	}
	routes, rows := 0, 0
	err = engine.runPromptEpisode(ctx, PromptRequest{Message: "only once", Source: "user"}, func(event EngineEvent) bool {
		if event.Type == "user_message" {
			rows++
		}
		return true
	}, func(_ context.Context, _ *BuiltHandles, _ types.Model, _ core.RouteTurn) (core.ResolvedImageModel, bool, error) {
		routes++
		engine.SetPluginLastTarget(&target)
		return core.ResolvedImageModel{Model: target, ThinkingLevel: types.ThinkingLevelOff}, true, nil
	})
	last := engine.lastLoopAssistantMessage()
	if err != nil || routes != 1 || rows != 1 || calls.Load() != wantCalls || callsAtCompaction != wantCallsAtCompaction || compactionModel != "resolved" || last == nil || last.StopReason != agent.StopReasonStop {
		t.Fatalf("routes=%d rows=%d calls=%d callsAtCompaction=%d compactionModel=%q assistant=%+v error=%v", routes, rows, calls.Load(), callsAtCompaction, compactionModel, last, err)
	}
	if state := engine.BuiltHandles().TurnAgent.State(); state.Model.Provider != PluginProvider || state.Model.ID != "router" {
		t.Fatalf("routed target leaked into session agent state: %+v", state.Model)
	}
}

func TestProductionPromptRefreshesRejectedUnexpiredOAuth(t *testing.T) {
	var oldRequests, newRequests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer old":
			oldRequests.Add(1)
			http.Error(w, "fixture token rejected", http.StatusUnauthorized)
		case "Bearer new":
			newRequests.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			http.Error(w, "missing fixture token", http.StatusBadRequest)
		}
	}))
	defer provider.Close()
	dir := t.TempDir()
	modelPath := filepath.Join(dir, "models.json")
	t.Setenv("BEEHIVE_TEST_REJECTED_AUTH_KEY", "")
	models := fmt.Sprintf(`{"providers":{"openai":{"api":"openai-completions","baseUrl":%q,"apiKey":"BEEHIVE_TEST_REJECTED_AUTH_KEY","models":[{"id":"shared","name":"Shared"}]}}}`, provider.URL+"/v1")
	for path, body := range map[string]string{modelPath: models, filepath.Join(dir, "settings.json"): `{"retry":{"maxRetries":1,"baseDelayMs":1}}`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("openai"), Model: new("shared")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		engine.Close()
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
			handles.Session.Provisioner.KillAndWait()
		}
	}()
	oauth := &rejectedTestOAuth{}
	auth := core.NewInMemoryAuthStorageWithoutEnv(core.AuthStorageData{}, oauth)
	auth.Set("openai", core.AuthCredential{Type: "oauth", Access: "old", Refresh: new("fixture-refresh"), Expires: time.Now().Add(time.Hour).UnixMilli()})
	engine.requestAuth = auth
	engine.SetModelRegistry(core.NewFileModelRegistry(auth, modelPath))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows := 0
	err = engine.RunPrompt(ctx, PromptRequest{Message: "only once", Source: "user"}, func(event EngineEvent) bool {
		if event.Type == "user_message" {
			rows++
		}
		return true
	})
	last := engine.lastLoopAssistantMessage()
	if err != nil || rows != 1 || oauth.refreshes != 1 || oldRequests.Load() != 1 || newRequests.Load() != 1 || last == nil || last.StopReason != agent.StopReasonStop {
		t.Fatalf("old requests=%d, new requests=%d, refreshes=%d, rows=%d, assistant=%+v, err=%v", oldRequests.Load(), newRequests.Load(), oauth.refreshes, rows, last, err)
	}
}

func TestProductionPromptParksOnOverCapRateLimit(t *testing.T) {
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "60")
		http.Error(w, "fixture rate limit", http.StatusTooManyRequests)
	}))
	defer provider.Close()
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := "session-1"
	models := fmt.Sprintf(`{"providers":{"openai":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"shared","name":"Shared"}]}}}`, provider.URL+"/v1")
	for name, body := range map[string]string{
		"models.json":   models,
		"settings.json": `{"retry":{"maxRetries":1,"provider":{"maxRetryDelayMs":10,"waitForUsage":{"pauseUntilReset":true,"maxParks":1}}}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), path, `{"type":"session","version":3,"id":"session-1","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`); err != nil {
		t.Fatal(err)
	}
	jobsPath := filepath.Join(dir, "jobs.json")
	openWorker := func(store *core.AgentCronJobStore) (*Worker, *AgentSessionEngine) {
		engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("openai"), Model: new("shared"),
			SupervisorLink: &SupervisorLinkConfig{ActiveSessionID: "active-1"}, CronStore: &KernelCronWiring{Store: store}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			engine.Close()
			if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
				handles.Session.Provisioner.KillAndWait()
			}
		})
		engine.SetSessionFile(&path)
		worker := NewWorker(WorkerConfig{ActiveSessionID: "active-1"}, engine)
		worker.Core.Store, err = OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		worker.installWorkerEngineWiring(engine)
		return worker, engine
	}
	store := core.NewAgentCronJobStore(jobsPath)
	worker, engine := openWorker(store)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var final string
	if err := engine.RunPrompt(ctx, PromptRequest{Message: "test", Source: "user"}, func(event EngineEvent) bool {
		if event.Type == "auto_retry_end" {
			final = rawStringValue(rawObject(event.Payload)["finalError"])
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	park := engine.QuotaPark()
	jobs, err := store.List()
	if err != nil || requests.Load() != 1 || !strings.Contains(final, "and will resume automatically") || park == nil || park.JobID == nil || len(jobs) != 1 || jobs[0].ID != *park.JobID || jobs[0].Prompt != core.QuotaResumeMarkerText {
		t.Fatalf("request count=%d, final=%q, park=%+v, jobs=%+v, error=%v", requests.Load(), final, park, jobs, err)
	}
	reopened := core.InMemory(dir)
	reopened.SetSessionFile(path, nil)
	record := reopened.LatestQuotaPark()
	if record == nil || record.JobID == nil || *record.JobID != *park.JobID || record.ResumeAtMS != park.ResumeAtMS || record.ParkCount != park.ParkCount {
		t.Fatalf("durable park = %+v, live = %+v", record, park)
	}
	if got := worker.Core.Store.Entries[len(worker.Core.Store.Entries)-1]; got.Type != "custom" {
		t.Fatalf("worker store did not receive the quota record: %+v", got)
	}
	restartedWorker, restarted := openWorker(core.NewAgentCronJobStore(jobsPath))
	model, err := restarted.ResolveModel()
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.EnsureCoreSessionAsync(ctx, model); err != nil {
		t.Fatal(err)
	}
	if got := restarted.QuotaPark(); !reflect.DeepEqual(got, park) {
		t.Fatalf("quota park after restart = %+v, want %+v", got, park)
	}
	restarted.ResumeQuotaParkAfterModelCall(true)
	if got := restartedWorker.Core.Store.Entries[len(restartedWorker.Core.Store.Entries)-1]; rawStringValue(got.Fields["customType"]) != core.ProviderQuotaResumeEntry {
		t.Fatalf("worker store did not receive the quota resume: %+v", got)
	}
	reopened.SetSessionFile(path, nil)
	if got := core.ScanQuotaParkEntries(reopened.GetAllEntries()); !got.Resumed || got.Park != nil {
		t.Fatalf("durable quota state after waking = %+v", got)
	}
}

func TestProductionPromptFailsOverAndRestoresPrimary(t *testing.T) {
	var primaryRequests, backupRequests atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryRequests.Add(1)
		http.Error(w, "temporary failure", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupRequests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer backup.Close()
	dir := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"openai":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"shared","name":"Shared"}]},"deepseek":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"shared","name":"Shared"}]}}}`, primary.URL+"/v1", backup.URL+"/v1")
	for name, body := range map[string]string{"models.json": models, "settings.json": `{"retry":{"maxRetries":0,"failover":{"enabled":true,"maxRetries":0}}}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("openai"), Model: new("shared")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		engine.Close()
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
			handles.Session.Provisioner.KillAndWait()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var events []string
	err = engine.RunPrompt(ctx, PromptRequest{Message: "only once", Source: "user"}, func(event EngineEvent) bool {
		switch event.Type {
		case "user_message", "auto_retry_start", "auto_retry_end":
			events = append(events, event.Type)
		}
		return true
	})
	model, modelErr := engine.SessionModel()
	last := engine.lastLoopAssistantMessage()
	if err != nil || modelErr != nil || primaryRequests.Load() != 1 || backupRequests.Load() != 1 || last == nil || last.StopReason != agent.StopReasonStop || model.Provider != "openai" || !reflect.DeepEqual(events, []string{"user_message", "auto_retry_start", "auto_retry_end"}) {
		t.Fatalf("events=%v, primary calls=%d, backup calls=%d, assistant=%+v, model=%s, errors=%v/%v", events, primaryRequests.Load(), backupRequests.Load(), last, model.Provider, err, modelErr)
	}
}

func TestProductionPromptRetriesWithoutReadmittingUser(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"retry":{"enabled":true,"maxRetries":1,"baseDelayMs":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir,
		FauxScript: new(`{"responses":[{"stopReason":"error","errorMessage":"temporary provider failure"},"recovered"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		engine.Close()
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
			handles.Session.Provisioner.KillAndWait()
		}
	}()
	var events []string
	err = engine.RunPrompt(context.Background(), PromptRequest{Message: "only once", Source: "user"}, func(event EngineEvent) bool {
		switch event.Type {
		case "user_message", "auto_retry_start", "auto_retry_end":
			events = append(events, event.Type)
		}
		return true
	})
	last := engine.lastLoopAssistantMessage()
	want := []string{"user_message", "auto_retry_start", "auto_retry_end"}
	if err != nil || last == nil || last.StopReason != agent.StopReasonStop || !reflect.DeepEqual(events, want) {
		t.Fatalf("events=%v, final assistant=%+v, err=%v", events, last, err)
	}
}

func TestProductionPromptResumesQuotaParkAfterSuccess(t *testing.T) {
	for _, tc := range []struct {
		prompt     string
		wantMarker bool
	}{
		{"try again", true},
		{core.QuotaResumeMarkerText, false},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			dir := t.TempDir()
			engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir,
				FauxScript: new(`{"responses":["recovered"]}`)})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				engine.Close()
				if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
					handles.Session.Provisioner.KillAndWait()
				}
			}()
			ctx := context.Background()
			model, err := engine.ResolveModel()
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.EnsureCoreSessionAsync(ctx, model); err != nil {
				t.Fatal(err)
			}
			engine.SetQuotaPark(&QuotaParkState{ParkCount: 1, ResumeAtMS: uint64(time.Now().Add(time.Hour).UnixMilli())})
			var markers []string
			engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(work any) error {
				if admitted, ok := work.(GoalTurnEndWork); ok {
					markers = append(markers, admitted.Request.Message)
				}
				return nil
			}})
			if err := engine.RunPrompt(ctx, PromptRequest{Message: tc.prompt, Source: "user"}, func(EngineEvent) bool { return true }); err != nil {
				t.Fatal(err)
			}
			if engine.QuotaPark() != nil {
				t.Fatal("successful live turn retained the quota park")
			}
			if tc.wantMarker && !reflect.DeepEqual(markers, []string{core.QuotaResumeMarkerText}) || !tc.wantMarker && len(markers) != 0 {
				t.Fatalf("unexpected resume markers: %q", markers)
			}
		})
	}
}

func TestRunModelTurnResumesQuotaParkAfterSuccess(t *testing.T) {
	for _, test := range []struct {
		name       string
		prompt     string
		wantMarker bool
	}{
		{name: "early success", prompt: "continue", wantMarker: true},
		{name: "wake probe", prompt: core.QuotaResumeMarkerText},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider, modelID, apiKey := "provider", "model", "token"
			model := types.Model{ID: modelID, Name: "Model", Provider: provider, Api: "openai-completions"}
			engine := &AgentSessionEngine{
				config:           AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
				modelSelection:   NewModelSelectionState(EngineModelSelection{Provider: &provider, Model: &modelID, APIKey: &apiKey}),
				modelRegistry:    core.NewModelRegistry([]types.Model{model}, []string{provider}),
				goalContinuation: &GoalContinuationGate{},
			}
			engine.SetQuotaPark(&QuotaParkState{ParkCount: 1, ResumeAtMS: core.NowMillis() + 60_000})
			var admitted []GoalTurnEndWork
			engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(work any) error {
				if continuation, ok := work.(GoalTurnEndWork); ok {
					admitted = append(admitted, continuation)
				}
				return nil
			}})
			result := engine.RunModelTurn(context.Background(), ModelTurnOptions{
				Admission:  FreshPrompt,
				Prompt:     TurnPrompt{Kind: TurnPromptUser, Text: test.prompt},
				QuickRetry: core.ProviderRetryPolicy{Enabled: false}, QuickRetryConfigured: true,
				Failover: core.ProviderFailoverPolicy{Enabled: false}, FailoverConfigured: true,
				QuotaPark: core.ProviderParkPolicy{PauseUntilReset: false}, QuotaParkConfigured: true,
				Candidates: []types.Model{{Provider: provider, ID: modelID}},
				RunOnce: func(bool, []types.ModelChangeEntry) (TurnOnce, error) {
					return TurnOnce{Kind: TurnOnceMessage, Assistant: &agent.AssistantMessage{}}, nil
				},
			})
			if result.Kind != AgentTurnSettled {
				t.Fatalf("turn result = %+v, want settled", result)
			}
			if engine.QuotaPark() != nil {
				t.Fatal("successful model call retained the quota park")
			}
			if test.wantMarker {
				if len(admitted) != 1 || admitted[0].Request.Message != core.QuotaResumeMarkerText || admitted[0].PendingHandle != nil {
					t.Fatalf("early resume admission = %+v, want one unguarded quota marker", admitted)
				}
			} else if len(admitted) != 0 {
				t.Fatalf("wake probe admitted a duplicate marker: %+v", admitted)
			}
		})
	}
}

func TestRequestedCompactionContinuesTurnWithoutGoal(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"reply\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("openai"), Model: new("text"), APIKey: new("fixture")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		engine.Close()
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
			handles.Session.Provisioner.KillAndWait()
		}
	}()
	model := types.Model{Provider: "openai", ID: "text", Name: "Text", Api: "openai-completions", BaseURL: provider.URL, Input: []types.ModelInput{"text"}, ContextWindow: 100000, MaxTokens: 1000}
	engine.SetModelRegistry(core.NewModelRegistryWithAuth([]types.Model{model}, engine.requestAuthStore()))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := engine.EnsureCoreSessionAsync(ctx, model); err != nil {
		t.Fatal(err)
	}
	engine.BuiltHandles().AutonomousBoundary.TurnBoundary.ScheduleCompaction(nil)
	engine.BindSessionOperations(nil, func(context.Context, CompactionRequest) (CompactionOutcome, error) {
		return CompactionOutcome{Kind: "compacted", Run: &CompactionRun{Result: json.RawMessage(`{"summary":"short","tokensBefore":20}`), Entry: json.RawMessage(`{"type":"compaction","summary":"short"}`)}}, nil
	}, nil, nil)
	if err := engine.RunPromptWithOverflow(ctx, PromptRequest{Message: "continue after compaction", Source: "user"}, func(EngineEvent) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("provider calls = %d, want resumed model turn", calls.Load())
	}
}
