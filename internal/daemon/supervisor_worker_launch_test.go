package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestWorkerWaitSignalsCompletionOnce(t *testing.T) {
	worker := newOperatingSystemWorker(&exec.Cmd{}, 0)
	select {
	case <-worker.Done():
		t.Fatal("completion signaled before wait")
	default:
	}
	first := worker.Wait()
	if first == nil {
		t.Fatal("unstarted command wait unexpectedly succeeded")
	}
	select {
	case <-worker.Done():
	default:
		t.Fatal("wait did not signal completion")
	}
	if second := worker.Wait(); second != first {
		t.Fatalf("repeated wait returned %v, want original %v", second, first)
	}
}

func TestSpawnIdentityMatchesRegistration(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	old := "old-instance"
	const id, token = "worker", "secret"
	resident := NewResidentWorker(id, WorkerDescriptor{WorkerID: id, RootActiveSessionID: id, SocketPath: "/worker.sock", AuthenticationToken: token, WorkerInstanceID: &old}, filepath.Join(supervisor.descriptorDir, "worker.json"))
	supervisor.registry.Insert(resident)
	snapshot, err := supervisor.WorkerSpawnSnapshot(t.Context(), resident)
	if err != nil {
		t.Fatal(err)
	}
	instance := snapshot.InternalEnvironment[WorkerInstanceIDEnv]
	if instance == "" || instance == old || snapshot.Descriptor.WorkerInstanceID == nil || *snapshot.Descriptor.WorkerInstanceID != instance {
		t.Fatalf("snapshot instance mismatch: env=%q descriptor=%v", instance, snapshot.Descriptor.WorkerInstanceID)
	}
	snapshot.Descriptor.PID = uint64(os.Getpid())
	snapshot.Descriptor.Lifecycle = "starting"
	if err := supervisor.PublishSpawnedWorkerDescriptor(t.Context(), resident, snapshot.Descriptor, WorkerSpawnUnsynced, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := workerdescriptors.Read(resident.DescriptorPath)
	if err != nil {
		t.Fatal(err)
	}
	var persisted WorkerProcessDescriptor
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	current := resident.DescriptorSnapshot()
	if persisted.WorkerInstanceID == nil || *persisted.WorkerInstanceID != instance || current.WorkerInstanceID == nil || *current.WorkerInstanceID != instance {
		t.Fatalf("published instance mismatch: disk=%v resident=%v env=%q", persisted.WorkerInstanceID, current.WorkerInstanceID, instance)
	}
	supervisor.rosterMu.Lock()
	generation := supervisor.roster.watermarks[id].instance
	supervisor.rosterMu.Unlock()
	if generation != instance {
		t.Fatalf("roster generation = %q, want %q", generation, instance)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	response := supervisor.HandleWorkerRegister(ctx, "register", "worker_register", WorkerRegistration{ActiveSessionID: id, SocketPath: "/worker.sock", PID: os.Getpid(), WorkerInstanceID: &instance}, token)
	if !response.Success {
		t.Fatalf("registration failed: %+v", response)
	}
	current = resident.DescriptorSnapshot()
	if current.WorkerInstanceID == nil || *current.WorkerInstanceID != instance {
		t.Fatalf("registration instance mismatch: %v", current.WorkerInstanceID)
	}
}

func TestRecordCreatedWorkerPersistsSessionPathForReplay(t *testing.T) {
	dir := testDescriptorDir(t)
	descriptorPath := filepath.Join(dir, "worker.json")
	sessionFile := filepath.Join(dir, "created.jsonl")
	worker := NewResidentWorker("worker", WorkerDescriptor{}, descriptorPath)
	summary, err := json.Marshal(map[string]string{"sessionId": "created", "sessionFile": sessionFile})
	if err != nil {
		t.Fatal(err)
	}
	ops := supervisorWorkerLaunchOperations{supervisor: &Supervisor{}}
	if err := ops.RecordCreatedWorker(t.Context(), worker, summary); err != nil {
		t.Fatal(err)
	}
	raw, err := workerdescriptors.Read(descriptorPath)
	if err != nil {
		t.Fatal(err)
	}
	var persisted WorkerDescriptor
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"type": "create", "sessionPath": sessionFile}
	if got := CreateCommandPayload(persisted.CreateCommand); !reflect.DeepEqual(got, want) {
		t.Fatalf("replay payload = %v, want %v", got, want)
	}
}

func TestFreshWorkerDescriptorPreservesCreateFieldOrder(t *testing.T) {
	dir := t.TempDir()
	plan, err := PlanWorkerCreate(WorkerCreateInput{Config: map[string]json.RawMessage{
		"model": json.RawMessage(`"m"`), "rlmDepth": json.RawMessage(`2`),
	}, RuntimeMetadata: json.RawMessage(`{"rlmChildId":"child","z":1,"a":2}`)})
	if err != nil {
		t.Fatal(err)
	}
	ops := supervisorWorkerLaunchOperations{supervisor: &Supervisor{options: SupervisorOptions{SocketPath: filepath.Join(dir, "s")}, descriptorDir: dir}}
	resident, err := ops.NewResident(plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ops.RecordCreatedWorker(t.Context(), resident, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := workerdescriptors.Read(resident.DescriptorPath)
	if err != nil {
		t.Fatal(err)
	}
	var persisted WorkerProcessDescriptor
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	var command types.OrderedObject
	if err := json.Unmarshal(persisted.CreateCommand, &command); err != nil {
		t.Fatal(err)
	}
	want := []string{"cwd", "model", "rlmDepth", "rlmChildId", "runtimeMetadata"}
	if !reflect.DeepEqual(command.Keys, want) {
		t.Fatalf("create extension order = %v, want %v", command.Keys, want)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, command.Values["runtimeMetadata"]); err != nil {
		t.Fatal(err)
	}
	if got := compact.String(); got != `{"rlmChildId":"child","z":1,"a":2}` {
		t.Fatalf("runtime metadata = %s", got)
	}
}

func TestWorkerLaunchEnvironmentOverlayAndDepthRemoval(t *testing.T) {
	got := WorkerLaunchEnvironment(map[string]string{"base": "inherited", "replace": "base", "RLM_DEPTH": "7"}, map[string]string{"client": "yes", "replace": "client"}, map[string]string{"identity": "internal", "replace": "internal"})
	want := map[string]string{"base": "inherited", "client": "yes", "identity": "internal", "replace": "internal"}
	if len(got) != len(want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestPlanWorkerCreateRejectsConflictingAndUnsupportedFlags(t *testing.T) {
	noSession := true
	path := "session.jsonl"
	if _, err := PlanWorkerCreate(WorkerCreateInput{NoSession: &noSession, SessionPath: &path}); err == nil || !strings.Contains(err.Error(), "both no-session") {
		t.Fatalf("conflicting create accepted: %v", err)
	}
	continueRecent := true
	if _, err := PlanWorkerCreate(WorkerCreateInput{ContinueRecent: &continueRecent}); err == nil || !strings.Contains(err.Error(), "continueRecent is not supported") {
		t.Fatalf("continueRecent accepted: %v", err)
	}
}

func TestPlanWorkerCreateUsesSavedCWDForNullOverride(t *testing.T) {
	dir := t.TempDir()
	path := "saved"
	saved, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	transcript := `{"type":"session","version":3,"id":"saved","cwd":` + string(saved) + `,"timestamp":"2026-01-01T00:00:00Z"}` + "\n"
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), core.SessionIDFromRef(path), strings.TrimSpace(transcript)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ wire, want string }{
		{`null`, string(saved)},
		{`""`, `""`},
		{`"relative"`, `"relative"`},
	} {
		plan, err := PlanWorkerCreate(WorkerCreateInput{SessionPath: &path, Config: map[string]json.RawMessage{"cwd": json.RawMessage(tc.wire)}})
		if err != nil || string(plan.DurableRest["cwd"]) != tc.want {
			t.Errorf("cwd %s: durable cwd %s (%v), want %s", tc.wire, plan.DurableRest["cwd"], err, tc.want)
		}
	}
}

func TestPlanWorkerCreateOmitsNonStringLaunchConfig(t *testing.T) {
	plan, err := PlanWorkerCreate(WorkerCreateInput{Config: map[string]json.RawMessage{
		"sessionDir": json.RawMessage(`42`), "script": json.RawMessage(`false`),
		"provider": json.RawMessage(`null`), "model": json.RawMessage(`{}`),
		"apiKey": json.RawMessage(`[]`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sessionDir", "script", "provider", "model", "apiKey"} {
		if value, ok := plan.DurableRest[key]; ok {
			t.Errorf("non-string %s persisted: %s", key, value)
		}
	}
}

func TestPlanWorkerCreateCarriesRespawnConfiguration(t *testing.T) {
	input := WorkerCreateInput{Config: map[string]json.RawMessage{"cwd": json.RawMessage(`"/tmp"`), "model": json.RawMessage(`"m"`), "rlmDepth": json.RawMessage(`2`), "unknown": json.RawMessage(`true`)}}
	plan, err := PlanWorkerCreate(input)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"cwd": `"/tmp"`, "model": `"m"`, "rlmDepth": "2"} {
		if got := string(plan.DurableRest[key]); got != want {
			t.Errorf("%s=%s want %s", key, got, want)
		}
	}
	if _, ok := plan.DurableRest["unknown"]; ok {
		t.Fatal("unrecognized create config copied into durable command")
	}
}

type launchProcessFake struct{ killed bool }

func (p *launchProcessFake) ID() uint32  { return 10 }
func (p *launchProcessFake) Kill() error { p.killed = true; return nil }

type launchOpsFake struct {
	calls     []string
	summary   json.RawMessage
	noSession bool
	process   *launchProcessFake
	fail      string
}

func (f *launchOpsFake) add(name string) error {
	f.calls = append(f.calls, name)
	if f.fail == name {
		return errors.New(name)
	}
	return nil
}
func (f *launchOpsFake) ShuttingDown() bool { f.calls = append(f.calls, "shutdown?"); return false }
func (f *launchOpsFake) NewResident(WorkerCreatePlan, *string) (*ResidentWorker, error) {
	if e := f.add("resident"); e != nil {
		return nil, e
	}
	return &ResidentWorker{}, nil
}
func (f *launchOpsFake) RegisterResident(context.Context, *ResidentWorker) error {
	return f.add("register")
}
func (f *launchOpsFake) ScheduleOwnedWorkerCleanup(context.Context, *ResidentWorker) {
	f.calls = append(f.calls, "owned-cleanup")
}
func (f *launchOpsFake) ConnectDeadline() time.Time {
	f.calls = append(f.calls, "deadline")
	return time.Time{}
}
func (f *launchOpsFake) SpawnWorkerProcess(context.Context, *ResidentWorker, time.Time) (WorkerProcess, error) {
	if e := f.add("spawn"); e != nil {
		return nil, e
	}
	return f.process, nil
}
func (f *launchOpsFake) ConnectWorker(context.Context, *ResidentWorker, time.Time) error {
	return f.add("connect")
}
func (f *launchOpsFake) CreateOnWorker(context.Context, *ResidentWorker) (json.RawMessage, error) {
	if e := f.add("create"); e != nil {
		return nil, e
	}
	return f.summary, nil
}
func (f *launchOpsFake) NoSession(*ResidentWorker) bool                    { return f.noSession }
func (f *launchOpsFake) StopWorker(context.Context, *ResidentWorker) error { return f.add("stop") }
func (f *launchOpsFake) AbandonLaunch(_ context.Context, _ *ResidentWorker, p WorkerProcess) {
	f.calls = append(f.calls, "abandon")
	if p != nil {
		_ = p.Kill()
	}
}
func (f *launchOpsFake) RecordCreatedWorker(context.Context, *ResidentWorker, json.RawMessage) error {
	return f.add("record")
}
func (f *launchOpsFake) MarkSessionReady(*ResidentWorker) { f.calls = append(f.calls, "ready") }
func (f *launchOpsFake) SpawnMonitor(*ResidentWorker, WorkerProcess) {
	f.calls = append(f.calls, "monitor")
}

func TestNewResidentUsesDisplayIDForRootActiveSession(t *testing.T) {
	supervisor := &Supervisor{options: SupervisorOptions{SocketPath: "/tmp/supervisor.sock"}, descriptorDir: t.TempDir()}
	resident, err := (supervisorWorkerLaunchOperations{supervisor: supervisor}).NewResident(WorkerCreatePlan{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resident.WorkerID != resident.Descriptor.RootActiveSessionID || len(resident.WorkerID) != 12 {
		t.Fatalf("worker/root active session ids = %q/%q", resident.WorkerID, resident.Descriptor.RootActiveSessionID)
	}
	for _, digit := range resident.WorkerID {
		if !((digit >= '0' && digit <= '9') || (digit >= 'a' && digit <= 'f')) {
			t.Fatalf("worker id is not lowercase hexadecimal: %q", resident.WorkerID)
		}
	}
}

func TestLaunchWorkerRegistersBeforeSpawnAndTransfersToMonitor(t *testing.T) {
	f := &launchOpsFake{summary: json.RawMessage(`{"sessionFile":"/tmp/session"}`), process: &launchProcessFake{}}
	resident, summary, err := LaunchWorker(context.Background(), f, WorkerCreateInput{}, nil)
	if err != nil || resident == nil || string(summary) != string(f.summary) {
		t.Fatalf("resident=%v summary=%s err=%v", resident, summary, err)
	}
	want := []string{"shutdown?", "resident", "register", "owned-cleanup", "deadline", "spawn", "connect", "create", "record", "ready", "monitor"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v want %v", f.calls, want)
	}
}

func TestLaunchWorkerCleansUpWhenSessionedCreateHasNoFile(t *testing.T) {
	process := &launchProcessFake{}
	f := &launchOpsFake{summary: json.RawMessage(`{"id":"worker"}`), process: process}
	_, _, err := LaunchWorker(context.Background(), f, WorkerCreateInput{}, nil)
	if err == nil || !strings.Contains(err.Error(), "no session file") {
		t.Fatalf("err=%v", err)
	}
	want := []string{"shutdown?", "resident", "register", "owned-cleanup", "deadline", "spawn", "connect", "create", "stop", "abandon"}
	if !reflect.DeepEqual(f.calls, want) || !process.killed {
		t.Fatalf("calls=%v killed=%v", f.calls, process.killed)
	}
}

func TestCreateThinkingValidationMatchesAcrossBoundaries(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ raw, want string }{
		{`null`, "Invalid thinking level: expected a string"},
		{`"invalid"`, `Invalid thinking level "invalid". Valid values: off, minimal, low, medium, high, xhigh, max`},
	} {
		config := map[string]json.RawMessage{"thinking": json.RawMessage(tc.raw)}
		payload := json.RawMessage(`{"thinking":` + tc.raw + `}`)
		_, supervisorErr := PlanWorkerCreate(WorkerCreateInput{Config: config})
		_, workerErr := PrepareCreateRequest(payload, dir)
		for _, err := range []error{supervisorErr, workerErr} {
			if err == nil || err.Error() != tc.want {
				t.Errorf("thinking %s: got %v, want %q", tc.raw, err, tc.want)
			}
		}
	}
}

func TestPlanWorkerCreateFiltersEnvironmentAndCarriesThinkingAndRuntimeIdentity(t *testing.T) {
	input := WorkerCreateInput{
		Config:          map[string]json.RawMessage{"cwd": json.RawMessage(`"/tmp"`), "thinking": json.RawMessage(`"high"`)},
		LaunchEnv:       map[string]string{"RLM_DEPTH": "2", "PUBLIC": "yes", "BEEHIVE_INTERNAL_SECRET": "no"},
		ClientEnv:       map[string]string{"HERDR_PANE_ID": "pane", "OTHER": "drop"},
		RuntimeMetadata: json.RawMessage(`{"rlmChildId":"child","other":true}`),
	}
	plan, err := PlanWorkerCreate(input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.ModelSelection.Thinking == nil || *plan.ModelSelection.Thinking != "high" {
		t.Fatalf("thinking selection %+v", plan.ModelSelection)
	}
	if plan.LaunchEnv["RLM_DEPTH"] != "2" || plan.LaunchEnv["BEEHIVE_INTERNAL_SECRET"] != "" {
		t.Fatalf("launch env %#v", plan.LaunchEnv)
	}
	var client map[string]string
	if err := json.Unmarshal(plan.DurableRest["env"], &client); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(client, map[string]string{"HERDR_PANE_ID": "pane"}) {
		t.Fatalf("durable env %#v", client)
	}
	if string(plan.DurableRest["rlmChildId"]) != `"child"` || string(plan.DurableRest["runtimeMetadata"]) != string(input.RuntimeMetadata) {
		t.Fatalf("runtime metadata rest %#v", plan.DurableRest)
	}
}
