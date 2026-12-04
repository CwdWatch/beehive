package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

// WorkerLaunchEnvironment overlays client launch values and then internal identity
// values over the inherited daemon environment. RLM_DEPTH is always removed so a
// worker launched from an agent shell starts at depth zero.
func WorkerLaunchEnvironment(inherited, clientLaunch, internal map[string]string) map[string]string {
	env := make(map[string]string, len(inherited)+len(clientLaunch)+len(internal))
	for key, value := range inherited {
		env[key] = value
	}
	for key, value := range clientLaunch {
		env[key] = value
	}
	for key, value := range internal {
		env[key] = value
	}
	delete(env, "RLM_DEPTH")
	return env
}

var durableCreateConfigKeys = []string{
	"rlmDepth", "rlmMaxDepth", "parentSessionPath", "models", "childScript",
	"spawnedByRequestId", "systemPrompt", "appendSystemPrompt", "skills",
	"promptTemplates", "autonomous", "executionMode",
}

// WorkerCreatePlan is the validated, durable subset of a create request required
// to start or later respawn a worker. Client launch environment is transient.
type EngineModelSelection struct {
	Provider *string
	Model    *string
	APIKey   *string
	Thinking *string
}

type WorkerCreatePlan struct {
	ModelSelection    EngineModelSelection
	NoSession         *bool
	SessionPath       *string
	SessionDir        *string
	TelemetryDisabled bool
	DurableRest       map[string]json.RawMessage
	LaunchEnv         map[string]string
}

type WorkerCreateInput struct {
	NoSession         *bool
	ContinueRecent    *bool
	SessionPath       *string
	Config            map[string]json.RawMessage
	TelemetryDisabled *bool
	LaunchEnv         map[string]string
	ClientEnv         map[string]string
	RuntimeMetadata   json.RawMessage
}

func configString(config map[string]json.RawMessage, key string) (string, bool, error) {
	raw, ok := config[key]
	if !ok {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, fmt.Errorf("config %s must be a string: %w", key, err)
	}
	return value, true, nil
}

// ResolveWorkerCreateCWD pins a path-only reopen to its absolute session path,
// then uses saved cwd when available. An explicit cwd retains relative semantics.
func ResolveWorkerCreateCWD(sessionPath *string, explicitCWD *string) (*string, string, error) {
	var resolved *string
	if sessionPath != nil {
		value := *sessionPath
		if explicitCWD == nil {
			if strings.HasPrefix(value, "~") {
				var err error
				value, err = ExpandTilde(value)
				if err != nil {
					return nil, "", err
				}
			}
			abs, err := filepath.Abs(value)
			if err != nil {
				return nil, "", err
			}
			value = abs
		}
		resolved = &value
	}
	savedCWD := ""
	if explicitCWD == nil && resolved != nil {
		if info, ok := ReadSessionInfo(*resolved); ok {
			savedCWD = info.Cwd
		}
	}
	if savedCWD != "" {
		if info, err := os.Stat(savedCWD); err != nil || !info.IsDir() {
			return nil, "", fmt.Errorf("saved session directory is unavailable: %s; supply an explicit cwd to reopen elsewhere", savedCWD)
		}
	}
	cwd := savedCWD
	if explicitCWD != nil {
		cwd = *explicitCWD
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if cwd == "" {
		cwd = string(os.PathSeparator)
	}
	return resolved, cwd, nil
}

// PlanWorkerCreate validates the incompatible create flags and preserves the
// create-time configuration fields needed for faithful worker respawn.
func PlanWorkerCreate(input WorkerCreateInput) (WorkerCreatePlan, error) {
	config := input.Config
	if config == nil {
		config = map[string]json.RawMessage{}
	}
	var explicitCWD *string
	if raw, ok := config["cwd"]; ok {
		var value string
		if json.Unmarshal(raw, &value) == nil {
			explicitCWD = &value
		}
	}
	sessionPath, cwd, err := ResolveWorkerCreateCWD(input.SessionPath, explicitCWD)
	if err != nil {
		return WorkerCreatePlan{}, err
	}
	if input.NoSession != nil && *input.NoSession && sessionPath != nil {
		return WorkerCreatePlan{}, fmt.Errorf("session cannot be both no-session and session-pathed")
	}
	if input.ContinueRecent != nil && *input.ContinueRecent {
		return WorkerCreatePlan{}, fmt.Errorf("continueRecent is not supported: pass sessionPath to reopen a session, or open one through the agents view")
	}
	rest := map[string]json.RawMessage{}
	cwdJSON, _ := json.Marshal(cwd)
	rest["cwd"] = cwdJSON
	for _, key := range []string{"sessionDir", "name", "script", "provider", "model", "apiKey"} {
		if v, ok := config[key]; ok {
			rest[key] = append(json.RawMessage(nil), v...)
		}
	}
	if raw, ok := config["thinking"]; ok {
		var level string
		if json.Unmarshal(raw, &level) != nil {
			return WorkerCreatePlan{}, fmt.Errorf("Invalid thinking level: expected a string")
		}
		valid := map[string]bool{"off": true, "minimal": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true}
		if !valid[level] {
			return WorkerCreatePlan{}, fmt.Errorf("invalid thinking level %q; valid values: off, minimal, low, medium, high, xhigh, max", level)
		}
		rest["thinking"] = append(json.RawMessage(nil), raw...)
	}
	for _, key := range durableCreateConfigKeys {
		if v, ok := config[key]; ok {
			rest[key] = append(json.RawMessage(nil), v...)
		}
	}
	if raw := input.RuntimeMetadata; len(raw) > 0 {
		var metadata map[string]json.RawMessage
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return WorkerCreatePlan{}, fmt.Errorf("invalid runtime metadata: %w", err)
		}
		if childID, ok := metadata["rlmChildId"]; ok {
			rest["rlmChildId"] = append(json.RawMessage(nil), childID...)
		}
		rest["runtimeMetadata"] = append(json.RawMessage(nil), raw...)
	}
	var sessionDir *string
	if raw, ok := config["sessionDir"]; ok {
		var v string
		if json.Unmarshal(raw, &v) == nil {
			sessionDir = &v
		}
	}
	launchEnv := types.CollectLaunchEnv(input.LaunchEnv)
	if len(launchEnv) == 0 {
		launchEnv = nil
	}
	plan := WorkerCreatePlan{NoSession: input.NoSession, SessionPath: sessionPath, SessionDir: sessionDir, DurableRest: rest, LaunchEnv: launchEnv}
	plan.ModelSelection.Provider = optionalConfigString(config, "provider")
	plan.ModelSelection.Model = optionalConfigString(config, "model")
	plan.ModelSelection.APIKey = optionalConfigString(config, "apiKey")
	plan.ModelSelection.Thinking = optionalConfigString(config, "thinking")
	clientEnv := types.FilterClientEnv(input.ClientEnv)
	if len(clientEnv) > 0 {
		encoded, err := json.Marshal(clientEnv)
		if err != nil {
			return WorkerCreatePlan{}, err
		}
		rest["env"] = encoded
	}
	plan.TelemetryDisabled = input.TelemetryDisabled != nil && *input.TelemetryDisabled
	return plan, nil
}

// WorkerProcess is the kill/wait handle retained by a crash monitor.
type WorkerProcess interface {
	ID() uint32
	Kill() error
}

// WorkerLaunchOperations contains the process- and descriptor-specific actions
// around the launch transaction. It keeps orchestration ordering explicit and
// lets each action preserve its native daemon implementation.
type WorkerLaunchOperations interface {
	ShuttingDown() bool
	NewResident(WorkerCreatePlan, *string) (*ResidentWorker, error)
	RegisterResident(context.Context, *ResidentWorker) error
	ScheduleOwnedWorkerCleanup(context.Context, *ResidentWorker)
	ConnectDeadline() time.Time
	SpawnWorkerProcess(context.Context, *ResidentWorker, time.Time) (WorkerProcess, error)
	ConnectWorker(context.Context, *ResidentWorker, time.Time) error
	CreateOnWorker(context.Context, *ResidentWorker) (json.RawMessage, error)
	NoSession(*ResidentWorker) bool
	StopWorker(context.Context, *ResidentWorker) error
	AbandonLaunch(context.Context, *ResidentWorker, WorkerProcess)
	RecordCreatedWorker(context.Context, *ResidentWorker, json.RawMessage) error
	MarkSessionReady(*ResidentWorker)
	SpawnMonitor(*ResidentWorker, WorkerProcess)
}

// LaunchWorker performs the create transaction in the required order: shutdown
// gate, validate, register before spawn, connect, create, persist identity, then
// expose routing and transfer process ownership to the monitor. Any pre-create
// failure abandons the partial resident and process.
func LaunchWorker(ctx context.Context, ops WorkerLaunchOperations, input WorkerCreateInput, ownerClientID *string) (*ResidentWorker, json.RawMessage, error) {
	if ops.ShuttingDown() {
		return nil, nil, fmt.Errorf("supervisor is shutting down")
	}
	plan, err := PlanWorkerCreate(input)
	if err != nil {
		return nil, nil, err
	}
	resident, err := ops.NewResident(plan, ownerClientID)
	if err != nil {
		return nil, nil, err
	}
	if err = ops.RegisterResident(ctx, resident); err != nil {
		return nil, nil, err
	}
	ops.ScheduleOwnedWorkerCleanup(ctx, resident)
	deadline := ops.ConnectDeadline()
	child, err := ops.SpawnWorkerProcess(ctx, resident, deadline)
	if err != nil {
		ops.AbandonLaunch(ctx, resident, nil)
		return nil, nil, err
	}
	if err = ops.ConnectWorker(ctx, resident, deadline); err != nil {
		ops.AbandonLaunch(ctx, resident, child)
		return nil, nil, err
	}
	summary, err := ops.CreateOnWorker(ctx, resident)
	if err != nil {
		ops.AbandonLaunch(ctx, resident, child)
		return nil, nil, err
	}
	if !ops.NoSession(resident) && sessionFileFromSummary(summary) == "" {
		_ = ops.StopWorker(ctx, resident)
		_ = child.Kill()
		ops.AbandonLaunch(ctx, resident, nil)
		return nil, nil, fmt.Errorf("session worker create returned no session file")
	}
	if err = ops.RecordCreatedWorker(ctx, resident, summary); err != nil {
		ops.AbandonLaunch(ctx, resident, child)
		return nil, nil, err
	}
	ops.MarkSessionReady(resident)
	ops.SpawnMonitor(resident, child)
	return resident, summary, nil
}

func sessionFileFromSummary(summary json.RawMessage) string {
	var value map[string]json.RawMessage
	if json.Unmarshal(summary, &value) != nil {
		return ""
	}
	var path string
	_ = json.Unmarshal(value["sessionFile"], &path)
	return path
}

func optionalConfigString(config map[string]json.RawMessage, key string) *string {
	var value string
	if raw, ok := config[key]; !ok || json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}
