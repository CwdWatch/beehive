package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkerChildrenReadDoesNotWaitForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(worker)
	release := worker.holdSessionLoopForTest(t)
	defer release()
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.DispatchCommand(context.Background(), "get_rlm_children", nil) }()
	select {
	case response := <-done:
		if response.Success {
			t.Fatal("expected unavailable engine")
		}
	case <-time.After(time.Second):
		t.Fatal("children read waited for session loop")
	}
}

func TestWorkerSteeringProbeDoesNotWaitForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	})
	release := worker.holdSessionLoopForTest(t)
	defer release()
	done := make(chan bool, 1)
	go func() { done <- workerHasQueuedSteering(worker) }()
	select {
	case queued := <-done:
		if !queued {
			t.Fatal("queued steering not observed")
		}
	case <-time.After(time.Second):
		t.Fatal("steering probe waited for session loop")
	}
}

func TestWorkerPromptSegmentEditUpdatesLiveAndPersistedPrompt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	artifacts := filepath.Join(home, "session-artifacts", "session")
	base := "base prompt"
	segments, err := core.OpenSessionPrompt(core.SystemPromptBreakdown{Assembled: base}, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{SystemPrompt: &base}})
	built := &core.SessionEngine{Session: &core.AgentSession{Agent: loop, PromptSegments: segments}}
	engine := &AgentSessionEngine{coreState: CoreSessionState{state: coreBuilt, handles: BuiltHandlesOf(built)}}
	engine.publishCoreStateLocked()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)

	response := worker.DispatchCommand(context.Background(), "session_prompt_segments", json.RawMessage(`{"edit":{"op":"add","name":"fixture","body":"new prompt"}}`))
	if !response.Success {
		t.Fatalf("edit failed: %v", response.Error)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `[{"name":"fixture","body":"new prompt","state":"added"}]` {
		t.Fatalf("response = %s", raw)
	}
	if got := loop.State().SystemPrompt; got != "new prompt" {
		t.Fatalf("live prompt = %q, want new prompt", got)
	}
	reopened, err := core.OpenSessionPrompt(core.SystemPromptBreakdown{Assembled: base}, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Effective(); got != "new prompt" {
		t.Fatalf("reopened prompt = %q, want new prompt", got)
	}
}

func TestWorkerAbortBashCancelsCurrentRun(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(worker)
	runCtx, ok := worker.userBash.Claim()
	if !ok {
		t.Fatal("could not claim user bash")
	}
	defer worker.userBash.Release()

	response := worker.DispatchCommand(context.Background(), "abort_bash", nil)
	if !response.Success {
		t.Fatalf("abort_bash failed: %v", response.Error)
	}
	select {
	case <-runCtx.Done():
	default:
		t.Fatal("abort_bash did not cancel the active run")
	}
}

func TestWorkerSetAutoRetryPersistsGlobalSetting(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	worker := NewWorker(WorkerConfig{AgentDir: agentDir, ActiveSessionID: "active"}, nil)
	setCreatedForTest(worker)
	worker.Core.CWD = cwd

	response := worker.DispatchCommand(context.Background(), "set_auto_retry", json.RawMessage(`{"enabled":true}`))
	if !response.Success {
		t.Fatalf("set_auto_retry failed: %v", response.Error)
	}
	stored, err := core.NewFileSettingsStorage(cwd, agentDir).Read(core.SettingsScopeGlobal)
	if err != nil || stored == nil {
		t.Fatalf("read global settings = %v, %v", stored, err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(*stored), &document); err != nil {
		t.Fatal(err)
	}
	retry, ok := document["retry"].(map[string]any)
	if !ok || retry["enabled"] != true {
		t.Fatalf("persisted retry settings = %#v", document["retry"])
	}
}

type workerRLMDepthEngine struct {
	SessionEngine
	depth  uint64
	global bool
}

func (e *workerRLMDepthEngine) RLMMaxDepthStatus() map[string]any {
	return map[string]any{"maxDepth": e.depth, "source": "chat"}
}

func (e *workerRLMDepthEngine) SetRLMMaxDepth(depth uint64, global bool) *string {
	e.depth, e.global = depth, global
	return nil
}

func TestWorkerRLMMaxDepthCommands(t *testing.T) {
	engine := &workerRLMDepthEngine{depth: 3}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)

	set := worker.DispatchCommand(context.Background(), "set_rlm_max_depth", json.RawMessage(`{"maxDepth":7,"global":true}`))
	if !set.Success {
		t.Fatalf("set_rlm_max_depth failed: %v", set.Error)
	}
	if engine.depth != 7 || !engine.global {
		t.Fatalf("engine update = depth %d, global %v", engine.depth, engine.global)
	}
	result := set.Data.(map[string]any)
	if result["source"] != "chat" || result["globalSaved"] != true {
		t.Fatalf("unexpected set result: %#v", result)
	}

	get := worker.DispatchCommand(context.Background(), "get_rlm_max_depth_status", nil)
	if !get.Success || get.Data.(map[string]any)["maxDepth"] != uint64(7) {
		t.Fatalf("get_rlm_max_depth_status = %#v, error %v", get.Data, get.Error)
	}
}

type workerGoalControlEngine struct {
	SessionEngine
	request GoalControlRequest
}

func (e *workerGoalControlEngine) ControlGoal(_ context.Context, request GoalControlRequest) (GoalControlOutcome, error) {
	e.request = request
	updated := json.RawMessage(`{"id":"goal-1"}`)
	return GoalControlOutcome{Response: json.RawMessage(`{"updated":true}`), GoalUpdate: &updated}, nil
}

func TestWorkerGoalControlDispatchPreservesUpdateFields(t *testing.T) {
	engine := &workerGoalControlEngine{}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)

	response := worker.DispatchCommand(context.Background(), "goal_control", json.RawMessage(`{"op":"update","objective":"finish task","tokenBudget":42}`))
	if !response.Success {
		t.Fatalf("goal_control failed: %v", response.Error)
	}
	if engine.request.Operation != "update" || engine.request.Objective == nil || *engine.request.Objective != "finish task" || engine.request.TokenBudget == nil || *engine.request.TokenBudget != 42 {
		t.Fatalf("goal control request = %#v", engine.request)
	}
	if string(response.Data.(json.RawMessage)) != `{"updated":true}` {
		t.Fatalf("goal control response = %#v", response.Data)
	}
}

func TestWorkerUnsupportedReattachDiagnostic(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	response := worker.DispatchCommand(context.Background(), "reattach", json.RawMessage(`{"type":"reattach"}`))
	if response.Success || response.Type != "reattach" || response.Error == nil {
		t.Fatalf("reattach response = %+v", response)
	}
	if *response.Error != "Unknown worker command: reattach" {
		t.Fatalf("reattach error = %q", *response.Error)
	}
}

func TestWorkerCommandRouting(t *testing.T) {
	cases := map[string]WorkerCommandHandler{
		"create":           WorkerHandlerHandleCreate,
		"prompt":           WorkerHandlerHandlePrompt,
		"prompt_and_wait":  WorkerHandlerHandlePrompt,
		"set_session_name": WorkerHandlerHandleRename,
		"list_kernel_bash": WorkerHandlerHandleKernelBashActivity,
		"heartbeat_update": WorkerHandlerHandleHeartbeatUpdate,
	}
	for command, want := range cases {
		got, ok := RouteWorkerCommand(command)
		if !ok || got != want {
			t.Errorf("RouteWorkerCommand(%q) = (%q, %v), want (%q, true)", command, got, ok, want)
		}
	}
	if got, ok := RouteWorkerCommand("not_a_worker_command"); ok {
		t.Fatalf("unknown command routed to %q", got)
	}
	if len(workerCommandHandlers) != 111 {
		t.Fatalf("routing table has %d commands, want all 111 worker commands", len(workerCommandHandlers))
	}
}

func TestClearedAgentMessageBounceHonorsRuneLimit(t *testing.T) {
	got := clearedAgentMessageBounceText(strings.Repeat("界", 20000), strings.Repeat("文", 20000))
	if utf8.RuneCountInString(got) != defaultAgentMessageMaxChars || !strings.HasPrefix(got, "Your agent message was cleared from ") {
		t.Fatalf("invalid bounded notice (%d runes)", utf8.RuneCountInString(got))
	}
}
func TestTranscriptPageReadsHistory(t *testing.T) {
	cases := []struct {
		name string
		page string
		want bool
	}{
		{name: "tail", page: `{"from":"end","limit":10}`, want: false},
		{name: "older end page", page: `{"from":"end","before":"entry-2","limit":10}`, want: true},
		{name: "start page", page: `{"from":"start","limit":10}`, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := transcriptPage(json.RawMessage(`{"page":` + tc.page + `}`))
			if page == nil || page.ReadsHistory() != tc.want {
				t.Fatalf("page = %#v, ReadsHistory want %v", page, tc.want)
			}
		})
	}
}

func TestTranscriptPageRejectsInvalidWireVariants(t *testing.T) {
	for _, raw := range []string{
		`null`,
		`{"from":"center","limit":1}`,
		`{"limit":1}`,
		`{"from":"start"}`,
		`{"from":"end","limit":-1}`,
	} {
		if page := transcriptPage(json.RawMessage(`{"page":` + raw + `}`)); page != nil {
			t.Errorf("accepted invalid page %s: %#v", raw, page)
		}
	}
}

func TestWorkflowContextCompactionWire(t *testing.T) {
	raw := workflowContextCompaction("summary", "repair")
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil || v["firstKeptEntryId"] != "" || v["customInstructions"] != "Context rewritten by workflow repair" {
		t.Fatalf("unexpected record: %s", raw)
	}
}

func TestWorkerGetCommandsAndResourceSnapshot(t *testing.T) {
	cwd := t.TempDir()
	source := core.SourceInfo{Path: filepath.Join(cwd, "resources.json"), Source: "user", Scope: core.ScopeUser, Origin: core.OriginTopLevel}
	argumentHint := "<query>"
	systemPrompt := "assembled system prompt"
	built := &core.SessionEngine{
		Session: &core.AgentSession{
			Agent:   agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{SystemPrompt: &systemPrompt}}),
			Session: core.NewSessionManager(cwd),
		},
		Skills:           []core.Skill{{Name: "search", Description: "search description", FilePath: filepath.Join(cwd, "skills", "search.md"), SourceInfo: source}},
		SkillDiagnostics: []core.ResourceDiagnostic{},
		PromptTemplates:  []core.PromptTemplate{{Name: "summarize", Description: "summary description", ArgumentHint: &argumentHint, FilePath: filepath.Join(cwd, "prompts", "summary.md"), SourceInfo: source}},
		AgentsFiles:      []core.ContextFile{{Path: filepath.Join(cwd, "AGENTS.md")}},
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: cwd, AgentDir: cwd})
	if err != nil {
		t.Fatal(err)
	}
	engine.AdoptHandles(built)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)

	systemPromptResponse := worker.DispatchCommand(context.Background(), "get_system_prompt", nil)
	systemPromptJSON, err := json.Marshal(systemPromptResponse.Data)
	var systemPromptData struct {
		SystemPrompt string `json:"systemPrompt"`
	}
	if err != nil || !systemPromptResponse.Success || json.Unmarshal(systemPromptJSON, &systemPromptData) != nil || systemPromptData.SystemPrompt != systemPrompt {
		t.Fatalf("get_system_prompt = %s, success %v, err %v", systemPromptJSON, systemPromptResponse.Success, err)
	}

	commandsResponse := worker.DispatchCommand(context.Background(), "get_commands", nil)
	if !commandsResponse.Success {
		t.Fatalf("get_commands failed: %v", commandsResponse.Error)
	}
	commandsJSON, err := json.Marshal(commandsResponse.Data)
	if err != nil {
		t.Fatal(err)
	}
	var commandData struct {
		Commands []map[string]any `json:"commands"`
	}
	if err := json.Unmarshal(commandsJSON, &commandData); err != nil {
		t.Fatal(err)
	}
	commands := commandData.Commands
	if len(commands) != 2 || commands[0]["name"] != "summarize" || commands[0]["source"] != "prompt" || commands[1]["name"] != "skill:search" || commands[1]["source"] != "skill" {
		t.Fatalf("get_commands data = %s", commandsJSON)
	}

	snapshotResponse := worker.DispatchCommand(context.Background(), "get_resource_snapshot", nil)
	if !snapshotResponse.Success {
		t.Fatalf("get_resource_snapshot failed: %v", snapshotResponse.Error)
	}
	snapshotJSON, err := json.Marshal(snapshotResponse.Data)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		ContextFiles []map[string]any `json:"contextFiles"`
		Skills       []map[string]any `json:"skills"`
		Prompts      []map[string]any `json:"prompts"`
		Diagnostics  struct {
			Skills  []json.RawMessage `json:"skills"`
			Prompts []json.RawMessage `json:"prompts"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal(snapshotJSON, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.ContextFiles) != 1 || len(snapshot.Skills) != 1 || len(snapshot.Prompts) != 1 || len(snapshot.Diagnostics.Skills) != 0 || len(snapshot.Diagnostics.Prompts) != 0 {
		t.Fatalf("resource snapshot data = %s", snapshotJSON)
	}
	if snapshot.Skills[0]["filePath"] != filepath.Join(cwd, "skills", "search.md") || snapshot.Prompts[0]["argumentHint"] != argumentHint {
		t.Fatalf("resource snapshot resources = %s", snapshotJSON)
	}
	for _, item := range []struct {
		entry    map[string]any
		wantType string
	}{
		{entry: snapshot.ContextFiles[0], wantType: "context_file"},
		{entry: snapshot.Skills[0], wantType: "skill"},
		{entry: snapshot.Prompts[0], wantType: "prompt"},
	} {
		artifact, ok := item.entry["artifact"].(map[string]any)
		if !ok || artifact["type"] != item.wantType {
			t.Fatalf("artifact reference = %#v, want type %q", item.entry["artifact"], item.wantType)
		}
	}
}

type workerRLMChildCommandEngine struct {
	SessionEngine
	cancelledID   string
	deletedID     string
	deleteOutcome string
}

func (e *workerRLMChildCommandEngine) CancelRlmChildRun(childID string) bool {
	e.cancelledID = childID
	return childID == "child-1"
}

func (e *workerRLMChildCommandEngine) DeleteRlmSubagent(childID string) (string, error) {
	e.deletedID = childID
	return e.deleteOutcome, nil
}

func TestWorkerRLMChildCommands(t *testing.T) {
	engine := &workerRLMChildCommandEngine{deleteOutcome: "running"}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)

	cancel := worker.DispatchCommand(context.Background(), "cancel_rlm_child", json.RawMessage(`{"childId":"child-1"}`))
	if !cancel.Success || engine.cancelledID != "child-1" {
		t.Fatalf("cancel_rlm_child = %#v, child id %q", cancel, engine.cancelledID)
	}
	var cancelResult RLMChildCancelResult
	cancelJSON, err := json.Marshal(cancel.Data)
	if err != nil || json.Unmarshal(cancelJSON, &cancelResult) != nil || !cancelResult.Cancelled {
		t.Fatalf("cancel_rlm_child data = %s, %v", cancelJSON, err)
	}

	delete := worker.DispatchCommand(context.Background(), "delete_rlm_subagent", json.RawMessage(`{"childId":"child-2"}`))
	if !delete.Success || engine.deletedID != "child-2" {
		t.Fatalf("delete_rlm_subagent = %#v, child id %q", delete, engine.deletedID)
	}
	var deleteResult RLMChildDeleteResult
	deleteJSON, err := json.Marshal(delete.Data)
	if err != nil || json.Unmarshal(deleteJSON, &deleteResult) != nil || deleteResult.Deleted || deleteResult.Reason != "running" {
		t.Fatalf("delete_rlm_subagent data = %s, %v", deleteJSON, err)
	}
}

func TestWorkerGetCommandsReturnsEmptyCommandsObject(t *testing.T) {
	cwd := t.TempDir()
	packageDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(packageDir, "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_PACKAGE_DIR", packageDir)
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: cwd, AgentDir: cwd})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(worker)

	response := worker.DispatchCommand(context.Background(), "get_commands", nil)
	if !response.Success {
		t.Fatalf("get_commands failed: %v", response.Error)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Commands []json.RawMessage `json:"commands"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if data.Commands == nil || len(data.Commands) != 0 {
		t.Fatalf("get_commands data = %s, want empty commands object", raw)
	}
}
