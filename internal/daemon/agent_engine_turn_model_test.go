package daemon

import (
	"context"
	"errors"
	"reflect"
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
	got, err := resolveModelTurnCandidates(models[0], registry, allowlist, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Provider != "backup-b" || got[0].ID != "same" {
		t.Fatalf("derived candidates = %#v", got)
	}
	configured := []agent.Model{{Provider: "backup-a", ID: "same"}, {Provider: "backup-b", ID: "same"}}
	got, err = resolveModelTurnCandidates(models[0], registry, allowlist, configured)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, configured) {
		t.Fatalf("explicit candidate chain = %#v, want %#v", got, configured)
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
			engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(work any) {
				if continuation, ok := work.(GoalTurnEndWork); ok {
					admitted = append(admitted, continuation)
				}
			}})
			result := engine.RunModelTurn(context.Background(), ModelTurnOptions{
				Admission:  FreshPrompt,
				Prompt:     TurnPrompt{Kind: TurnPromptUser, Text: test.prompt},
				QuickRetry: core.ProviderRetryPolicy{Enabled: false}, QuickRetryConfigured: true,
				Failover: core.ProviderFailoverPolicy{Enabled: false}, FailoverConfigured: true,
				QuotaPark: core.ProviderParkPolicy{PauseUntilReset: false}, QuotaParkConfigured: true,
				Candidates: []agent.Model{{Provider: provider, ID: modelID}},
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
