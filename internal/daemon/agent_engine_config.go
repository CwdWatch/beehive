package daemon

import (
	"context"
	"path/filepath"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// AgentEngineConfig holds process defaults and the worker-owned persistence and supervisor wiring.
type AgentEngineConfig struct {
	CWD                 string                `json:"cwd"`
	AgentDir            string                `json:"agentDir"`
	Provider            *string               `json:"provider,omitempty"`
	Model               *string               `json:"model,omitempty"`
	APIKey              *string               `json:"apiKey,omitempty"`
	Thinking            *string               `json:"thinking,omitempty"`
	SessionDir          *string               `json:"sessionDir,omitempty"`
	SessionFile         *string               `json:"sessionFile,omitempty"`
	FauxScript          *string               `json:"fauxScript,omitempty"`
	SupervisorLink      *SupervisorLinkConfig `json:"supervisorLink,omitempty"`
	TelemetryDisabled   *bool                 `json:"telemetryDisabled,omitempty"`
	CronStore           *KernelCronWiring     `json:"-"`
	QueuedSteeringProbe func() bool           `json:"-"`
}

// KernelCronWiring joins the shared scheduled-jobs store to post-mutation dispatch.
type KernelCronWiring struct {
	Store        *core.AgentCronJobStore
	Scheduled    *ScheduledJobs
	MutationHook func(core.RlmHeartbeatMutation)
}

// SupervisorLinkConfig authenticates this worker to its daemon supervisor.
type SupervisorLinkConfig struct {
	SocketPath      string `json:"socketPath"`
	ActiveSessionID string `json:"activeSessionId"`
	WorkerToken     string `json:"workerToken"`
}

// CreateSessionResources captures per-session settings supplied by the create request.
type CreateSessionResources struct {
	SystemPrompt       *string                     `json:"systemPrompt,omitempty"`
	AppendSystemPrompt []string                    `json:"appendSystemPrompt,omitempty"`
	Skills             []string                    `json:"skills,omitempty"`
	PromptTemplates    []string                    `json:"promptTemplates,omitempty"`
	Autonomous         *core.AgentAutonomousConfig `json:"autonomous,omitempty"`
	ExecutionMode      *string                     `json:"executionMode,omitempty"`
}

// StartupScope contains the create-time model filter and continuation flag.
type ScopedModel struct {
	Model         types.Model          `json:"model"`
	ThinkingLevel *types.ThinkingLevel `json:"thinkingLevel,omitempty"`
}

type StartupScope struct {
	ScopedModels []ScopedModel `json:"scopedModels,omitempty"`
	Patterns     []string      `json:"patterns,omitempty"`
	IsContinuing bool          `json:"isContinuing,omitempty"`
}

// RestoredSessionModel records the model restore decision for one durable session file.
type RestoredSessionModel struct {
	SessionFile     string  `json:"sessionFile"`
	Provider        *string `json:"provider,omitempty"`
	Model           *string `json:"model,omitempty"`
	FallbackMessage *string `json:"fallbackMessage,omitempty"`
}

// GoalRuntimeHandles retain the goal driver and its persistence manager after session adoption.
type GoalRuntimeHandles struct {
	Driver  *core.GoalDriver
	Session *core.SessionManager
	mu      sync.Mutex
}

// RlmChildUsageReport is one frozen, per-origin attribution batch from a child.
type RlmChildUsageReport struct {
	ReportID   string            `json:"reportId"`
	RLMChildID string            `json:"rlmChildId"`
	Batches    []ChildUsageBatch `json:"batches"`
}

// ChildUsageAttributionProducer is the worker-side usage producer contract.
type ChildUsageAttributionProducer interface {
	RecordChildUsage(context.Context, RlmChildUsageReport) bool
	ForgetChild(context.Context, string)
}

// ProducerUsageSink adapts the session's child-usage producer to the daemon-owned sink contract.
type ProducerUsageSink struct{ Producer ChildUsageAttributionProducer }

// Record forwards one child-usage report to the producer; a missing producer rejects it.
func (s ProducerUsageSink) Record(ctx context.Context, report RlmChildUsageReport) bool {
	return s.Producer != nil && s.Producer.RecordChildUsage(ctx, report)
}

// Forget removes an attribution when its child is removed.
func (s ProducerUsageSink) Forget(childID string) {
	if s.Producer != nil {
		s.Producer.ForgetChild(context.Background(), childID)
	}
}

// SessionPath returns the cleaned conversation path when the worker owns one.
func (c AgentEngineConfig) SessionPath() (string, bool) {
	if c.SessionFile == nil {
		return "", false
	}
	return filepath.Clean(*c.SessionFile), true
}
