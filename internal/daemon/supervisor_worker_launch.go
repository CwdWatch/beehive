package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	core "github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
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
type WorkerCreatePlan struct {
	ModelSelection    EngineModelSelection
	NoSession         *bool
	SessionPath       *string
	SessionDir        *string
	TelemetryDisabled bool
	DurableRest       map[string]json.RawMessage
	DurableRestKeys   []string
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
		if file, err := os.Stat(*resolved); err == nil && file.Mode().IsRegular() {
			if info, ok := ReadSessionInfo(*resolved); ok {
				savedCWD = info.Cwd
			}
		}
	}
	if savedCWD != "" {
		if info, err := os.Stat(savedCWD); err != nil || !info.IsDir() {
			return nil, "", fmt.Errorf("saved session directory is unavailable: %s; supply an explicit cwd to reopen elsewhere", savedCWD)
		}
	}
	if explicitCWD != nil {
		return resolved, *explicitCWD, nil
	}
	cwd := savedCWD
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
	explicitCWD := optionalConfigString(config, "cwd")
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
	var restKeys []string
	setRest := func(key string, value json.RawMessage) {
		if _, exists := rest[key]; !exists {
			restKeys = append(restKeys, key)
		}
		rest[key] = value
	}
	cwdJSON, _ := json.Marshal(cwd)
	setRest("cwd", cwdJSON)
	for _, key := range []string{"sessionDir", "name", "script", "provider", "model", "apiKey"} {
		if _, ok := rawJSONString(config[key]); ok {
			setRest(key, append(json.RawMessage(nil), config[key]...))
		}
	}
	thinking, err := createThinkingLevel(config)
	if err != nil {
		return WorkerCreatePlan{}, err
	}
	if thinking != nil {
		setRest("thinking", append(json.RawMessage(nil), config["thinking"]...))
	}
	for _, key := range durableCreateConfigKeys {
		if v, ok := config[key]; ok {
			setRest(key, append(json.RawMessage(nil), v...))
		}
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
	plan.ModelSelection.Thinking = thinking
	clientEnv := types.FilterClientEnv(input.ClientEnv)
	if len(clientEnv) > 0 {
		encoded, err := json.Marshal(clientEnv)
		if err != nil {
			return WorkerCreatePlan{}, err
		}
		setRest("env", encoded)
	}
	if raw := input.RuntimeMetadata; len(raw) > 0 {
		var metadata map[string]json.RawMessage
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return WorkerCreatePlan{}, fmt.Errorf("invalid runtime metadata: %w", err)
		}
		if childID, ok := metadata["rlmChildId"]; ok {
			setRest("rlmChildId", append(json.RawMessage(nil), childID...))
		}
		setRest("runtimeMetadata", append(json.RawMessage(nil), raw...))
	}
	plan.DurableRestKeys = restKeys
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
	value, ok := rawJSONString(config[key])
	if !ok {
		return nil
	}
	return &value
}

// WorkerSpawnDurability distinguishes a first create (atomic rename, no file
// sync) from replacement of an already-durable descriptor (sync before rename).
type WorkerSpawnDurability uint8

const (
	WorkerSpawnUnsynced WorkerSpawnDurability = iota
	WorkerSpawnSynced
)

type WorkerProcessDescriptor struct {
	Version                  uint32              `json:"version"`
	WorkerID                 string              `json:"workerId"`
	PID                      uint64              `json:"pid"`
	ProcessStartID           *string             `json:"processStartId,omitempty"`
	SocketPath               string              `json:"socketPath"`
	RecoveryJournalPath      string              `json:"recoveryJournalPath"`
	OrphanProcessJournalPath *string             `json:"orphanProcessJournalPath,omitempty"`
	SupervisorSocketPath     string              `json:"supervisorSocketPath"`
	AuthenticationToken      string              `json:"authenticationToken"`
	WorkerInstanceID         *string             `json:"workerInstanceId,omitempty"`
	RootActiveSessionID      string              `json:"rootActiveSessionId"`
	OwnerClientID            *string             `json:"ownerClientId,omitempty"`
	RootSessionID            *string             `json:"rootSessionId,omitempty"`
	SessionFile              *string             `json:"sessionFile,omitempty"`
	SessionDir               *string             `json:"sessionDir,omitempty"`
	TelemetryDisabled        *bool               `json:"telemetryDisabled,omitempty"`
	CreatedAt                string              `json:"createdAt"`
	UpdatedAt                string              `json:"updatedAt"`
	Lifecycle                string              `json:"lifecycle"`
	CreateCommand            json.RawMessage     `json:"createCommand"`
	ConsecutiveFailures      uint64              `json:"consecutiveFailures"`
	StopRequestedAt          *string             `json:"stopRequestedAt,omitempty"`
	ArchiveOnStop            *bool               `json:"archiveOnStop,omitempty"`
	LastFailureAt            *string             `json:"lastFailureAt,omitempty"`
	LastError                *string             `json:"lastError,omitempty"`
	Rest                     types.OrderedObject `json:"-"`
}

func (d WorkerProcessDescriptor) MarshalJSON() ([]byte, error) {
	type known WorkerProcessDescriptor
	base, err := json.Marshal(known(d))
	if err != nil {
		return nil, err
	}
	var object types.OrderedObject
	if err := json.Unmarshal(base, &object); err != nil {
		return nil, err
	}
	for _, key := range d.Rest.Keys {
		if _, exists := object.Values[key]; !exists {
			object.Set(key, d.Rest.Values[key])
		}
	}
	return json.Marshal(object)
}

// PersistWorkerProcessDescriptor mirrors persist_worker_at: clone/update the
// timestamp, pretty JSON, 0600 temp file and atomic rename, with fsync only for
// the synced replacement path.
func PersistWorkerProcessDescriptor(path string, descriptor WorkerProcessDescriptor, durability WorkerSpawnDurability) error {
	descriptor.UpdatedAt = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	content, err := marshalWorkerDescriptorPretty(descriptor)
	if err != nil {
		return fmt.Errorf("serialize worker descriptor: %w", err)
	}
	return writeWorkerDescriptorAtomic(path, content, durability == WorkerSpawnSynced)
}

func writeWorkerDescriptorAtomic(path string, content []byte, syncFile bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create descriptor directory: %w", err)
	}
	temp := strings.TrimSuffix(path, filepath.Ext(path)) + ".tmp-" + strconv.Itoa(os.Getpid())
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create %s: %w", temp, err)
	}
	_, writeErr := file.Write(content)
	if writeErr == nil && syncFile {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("write descriptor temp: %w", writeErr)
	}
	if closeErr != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("close descriptor temp: %w", closeErr)
	}
	_ = os.Chmod(temp, 0600)
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("persist %s: %w", path, err)
	}
	return nil
}

type WorkerSpawnSnapshot struct {
	Descriptor               WorkerProcessDescriptor
	DescriptorPath           string
	WorkerSocketPath         string
	OrphanProcessJournalPath string
	WorkingDirectory         string
	AgentDirectory           string
	Executable               string
	Arguments                []string
	InternalEnvironment      map[string]string
	ClientEnvironment        map[string]string
}
type WorkerSpawnOperations interface {
	WorkerSpawnSnapshot(context.Context, *ResidentWorker) (WorkerSpawnSnapshot, error)
	PublishSpawnedWorkerDescriptor(context.Context, *ResidentWorker, WorkerProcessDescriptor, WorkerSpawnDurability, *SpawnedWorker) error
}

type operatingSystemWorker struct {
	command *exec.Cmd
	pid     uint32
	once    sync.Once
	waitErr error
	done    chan struct{}
}

func newOperatingSystemWorker(command *exec.Cmd, pid uint32) *operatingSystemWorker {
	return &operatingSystemWorker{command: command, pid: pid, done: make(chan struct{})}
}

func (p *operatingSystemWorker) ID() uint32            { return p.pid }
func (p *operatingSystemWorker) Done() <-chan struct{} { return p.done }
func (p *operatingSystemWorker) Wait() error {
	p.once.Do(func() {
		p.waitErr = p.command.Wait()
		close(p.done)
	})
	return p.waitErr
}
func (p *operatingSystemWorker) Kill() error {
	if err := p.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	waitErr := p.Wait()
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return nil
	}
	return waitErr
}

// SpawnWorkerProcess starts the daemon's own image as a detached worker, writes
// the pid/start identity before readiness probing, and kills the process if any
// durable record or probe step fails.
func SpawnWorkerProcess(ctx context.Context, ops WorkerSpawnOperations, resident *ResidentWorker, connectDeadline time.Time, durability WorkerSpawnDurability) (*SpawnedWorker, error) {
	snapshot, err := ops.WorkerSpawnSnapshot(ctx, resident)
	if err != nil {
		return nil, err
	}
	if snapshot.OrphanProcessJournalPath == "" {
		snapshot.OrphanProcessJournalPath = orphanJournalPath(filepath.Dir(snapshot.DescriptorPath), snapshot.Descriptor.WorkerID+"-"+uuid.NewString())
	}
	if snapshot.WorkerSocketPath == "" {
		snapshot.WorkerSocketPath = snapshot.Descriptor.SocketPath
	}
	executable := snapshot.Executable
	productExecutable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve beehive executable: %w", err)
	}
	if executable == "" {
		if runtime.GOOS == "linux" {
			executable = "/proc/self/exe"
		} else {
			executable = productExecutable
		}
	}
	stderrPath := workerLogPath(snapshot.AgentDirectory, snapshot.Descriptor.WorkerID)
	stderr, err := openWorkerStderr(stderrPath)
	if err != nil {
		return nil, err
	}
	args := snapshot.Arguments
	if args == nil {
		args = []string{"worker"}
	}
	command := exec.Command(executable, args...)
	if runtime.GOOS == "linux" {
		command.Args[0] = strings.TrimSuffix(productExecutable, " (deleted)")
	}
	base := map[string]string{}
	for _, entry := range os.Environ() {
		if i := strings.IndexByte(entry, '='); i >= 0 {
			base[entry[:i]] = entry[i+1:]
		}
	}
	command.Env = mapToEnvironment(WorkerLaunchEnvironment(base, snapshot.ClientEnvironment, snapshot.InternalEnvironment))
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = stderr
	if info, e := os.Stat(snapshot.WorkingDirectory); e == nil && info.IsDir() {
		command.Dir = snapshot.WorkingDirectory
	}
	core.SetNewProcessGroup(command)
	if err := command.Start(); err != nil {
		_ = stderr.Close()
		hint := ""
		if strings.HasSuffix(executable, " (deleted)") {
			hint = "; the daemon executable was replaced while running. Restart the Beehive daemon"
		}
		return nil, fmt.Errorf("could not launch session worker %s using %s%s: %w", snapshot.Descriptor.WorkerID, executable, hint, err)
	}
	_ = stderr.Close()
	pid := uint32(command.Process.Pid)
	child := newOperatingSystemWorker(command, pid)
	path := snapshot.OrphanProcessJournalPath
	descriptor := snapshot.Descriptor
	descriptor.PID = uint64(pid)
	descriptor.ProcessStartID = GetProcessStartID(pid)
	descriptor.OrphanProcessJournalPath = &path
	descriptor.Lifecycle = "starting"
	worker := &SpawnedWorker{Child: child, Orphan: &OrphanGeneration{PID: pid, Path: path}, Reap: func(path string, pid uint32) { core.ReapWorkerOrphanProcesses(path, int(pid)) }}
	if err := ops.PublishSpawnedWorkerDescriptor(ctx, resident, descriptor, durability, worker); err != nil {
		if killErr := worker.Kill(); killErr != nil {
			err = errors.Join(err, killErr)
		}
		return nil, fmt.Errorf("publish spawned worker identity: %w", err)
	}
	go child.Wait()
	if err := ProbeWorkerSocket(ctx, descriptor.WorkerID, snapshot.WorkerSocketPath, connectDeadline); err != nil {
		_ = worker.Kill()
		tailErr := notReadyWorkerError(err, stderrPath)
		return nil, tailErr
	}
	return worker, nil
}

func mapToEnvironment(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+values[key])
	}
	return out
}

// ProbeWorkerSocket waits for listener readiness without exceeding the shared
// launch deadline; each attempt and pause is cancellation-aware.
func ProbeWorkerSocket(ctx context.Context, workerID, socketPath string, deadline time.Time) error {
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("session worker %s did not come up in time", workerID)
		}
		attempt := time.Duration(WorkerConnectProbeMS) * time.Millisecond
		if attempt > remaining {
			attempt = remaining
		}
		dialCtx, cancel := context.WithTimeout(ctx, attempt)
		conn, err := types.ConnectTransport(dialCtx, socketPath)
		cancel()
		if err == nil {
			_ = conn.Close()
			return nil
		}
		remaining = time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("session worker %s did not come up in time", workerID)
		}
		pause := time.Duration(WorkerConnectBackoffMS) * time.Millisecond
		if pause > remaining {
			pause = remaining
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func notReadyWorkerError(base error, logPath string) error {
	tail, err := readWorkerStderrTail(logPath)
	if err != nil {
		return fmt.Errorf("%w\n\nfailed to read session worker stderr log: %v", base, err)
	}
	if tail == "" {
		return base
	}
	var lines bytes.Buffer
	for _, line := range strings.Split(tail, "\n") {
		fmt.Fprintf(&lines, "  %s\n", strings.TrimSuffix(line, "\r"))
	}
	return fmt.Errorf("%w\n\nsession worker stderr (%s):\n%s", base, logPath, strings.TrimSuffix(lines.String(), "\n"))
}
