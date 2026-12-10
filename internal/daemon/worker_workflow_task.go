package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

type WorkflowDescription struct {
	Text    string
	Details json.RawMessage
	Summary *string
}

// describeWorkflowResult renders the durable custom-row text and details for a workflow result.
func describeWorkflowResult(name string, output json.RawMessage, runErr error, contextField string, memoryBackup string) WorkflowDescription {
	details := map[string]any{"workflow": name}
	text := ""
	var summary *string
	if runErr != nil {
		text = fmt.Sprintf("Workflow %s failed: %v", name, runErr)
		details["severity"] = "error"
		details["error"] = runErr.Error()
	} else {
		var pretty bytes.Buffer
		if json.Indent(&pretty, output, "", "  ") == nil {
			output = pretty.Bytes()
		}
		formatted := strings.TrimSpace(string(output))
		text = fmt.Sprintf("Workflow %s\n%s", name, formatted)
		details["severity"] = "info"
		details["output"] = output
		if contextField != "" {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(output, &fields)
			if raw := fields[contextField]; len(raw) > 0 {
				var candidate string
				if json.Unmarshal(raw, &candidate) == nil && strings.TrimSpace(candidate) != "" {
					summary = &candidate
				}
			}
		}
		if contextField != "" && summary == nil {
			text += "\nContext rewrite failed: the configured output field was empty."
			details["severity"] = "error"
			details["contextApplied"] = false
		}
	}
	if memoryBackup != "" {
		details["memoryApplied"] = true
		details["memoryBackup"] = memoryBackup
	}
	raw, _ := json.Marshal(details)
	return WorkflowDescription{Text: text, Details: raw, Summary: summary}
}

// workflowContinuation builds the human-priority follow-up after a successful interrupting workflow.
func workflowContinuation(runID string, busy bool) QueuedItem {
	policy := TurnDirect
	if busy {
		policy = TurnQueued
	}
	key := "workflow-continuation:" + runID
	return QueuedItem{Message: "Continue from the updated self.session state. Resume the interrupted task without repeating completed work.", Priority: PriorityHuman, QueueKey: &key, QueueVisible: busy, Policy: policy}
}

// workflowMemoryRewrite applies the configured output field. An apply failure
// replaces an otherwise successful workflow result with an error, matching the
// task's fail-closed memory semantics.
func workflowMemoryRewrite(output json.RawMessage, field string, apply func(json.RawMessage) (string, error)) (string, error) {
	if field == "" {
		return "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(output, &fields); err != nil {
		return "", fmt.Errorf("workflow memory output must be an object: %w", err)
	}
	value, ok := fields[field]
	if !ok {
		return "", fmt.Errorf("workflow memory output field %q is missing", field)
	}
	backup, err := apply(value)
	if err != nil {
		return "", fmt.Errorf("apply workflow memory rewrite: %w", err)
	}
	return backup, nil
}

// enqueueWorkflowContinuation inserts the continuation into the correct lane.
// Priority insertion preserves FIFO order among equal-priority work.
func enqueueWorkflowContinuation(core *SessionCore, runID string) {
	item := workflowContinuation(runID, core.Busy)
	if core.Busy {
		core.setQueue(LaneFollowUp, EnqueuePriority(core.followUpItems(), item))
	} else {
		core.setQueue(LaneSteering, EnqueuePriority(core.steeringItems(), item))
	}
}

// workflowResultCustomRow creates the persisted slash-command result row.
func workflowResultCustomRow(name string, description WorkflowDescription, timestamp uint64, customType string) json.RawMessage {
	row := struct {
		Role       string          `json:"role"`
		CustomType string          `json:"customType"`
		Content    string          `json:"content"`
		Display    bool            `json:"display"`
		Timestamp  uint64          `json:"timestamp"`
		Details    json.RawMessage `json:"details"`
	}{"custom", customType, description.Text, true, timestamp, description.Details}
	encoded, _ := json.Marshal(row)
	return encoded
}

// workflowRunRegistry returns the per-worker registry owned by the daemon child host.
func (w *Worker) workflowRunRegistry() (*WorkflowRunRegistry, error) {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return nil, fmt.Errorf("named workflows require a daemon-backed agent session")
	}
	host, err := engine.WorkflowHost()
	if err != nil {
		return nil, err
	}
	host.init()
	return host.workflows, nil
}

// HandleWorkflowRunStatus reports the status of a locally admitted workflow run.
func (w *Worker) HandleWorkflowRunStatus(payload json.RawMessage) DaemonResponse {
	const command = "get_workflow_run"
	var request struct {
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return responseFailure(nil, command, "invalid workflow run request", nil)
	}
	registry, err := w.workflowRunRegistry()
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	status, ok := registry.Status(request.RunID)
	if !ok {
		return responseFailure(nil, command, "Unknown workflow run", nil)
	}
	return responseSuccess(nil, command, status)
}

// HandleListWorkflows returns workflow names, definitions, and per-definition errors.
func (w *Worker) HandleListWorkflows() DaemonResponse {
	const command = "list_workflows"
	coreSnapshot := w.Snapshot()
	names, err := core.ListWorkflows(coreSnapshot.CWD, w.Config.AgentDir)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	definitions := make(map[string]any, len(names))
	errorsByName := make(map[string]string)
	for _, name := range names {
		definition, err := core.LoadWorkflow(coreSnapshot.CWD, w.Config.AgentDir, name)
		if err != nil {
			errorsByName[name] = err.Error()
			continue
		}
		definitions[name] = definition
	}
	return responseSuccess(nil, command, map[string]any{"names": names, "definitions": definitions, "errors": errorsByName})
}

type workflowMemoryApply struct {
	field string
	dir   string
	scope core.HarnessScope
}

// workflowMemoryTarget resolves where a memory-rewriting workflow's output lands.
func (w *Worker) workflowMemoryTarget(memory core.WorkflowHarnessMemory, input any) (*workflowMemoryApply, error) {
	data, ok := input.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Workflow input must be an object")
	}
	scope, err := WorkflowMemoryScopeFromValue(data[memory.ScopeInputField])
	if err != nil {
		return nil, err
	}
	if scope == WorkflowMemoryGlobal {
		return &workflowMemoryApply{memory.InteractiveApplyOutputField, core.GetGlobalHarnessStateDir(w.Config.AgentDir), core.HarnessScopeGlobal}, nil
	}
	snapshot := w.coreSnapshot()
	if snapshot.storeSlot == nil {
		return nil, fmt.Errorf("A saved session is required to rewrite local memory")
	}
	dir := core.LocalHarnessDirForLog(snapshot.SessionFilePath)
	if dir == nil {
		return nil, fmt.Errorf("Cannot resolve the local harness directory")
	}
	return &workflowMemoryApply{memory.InteractiveApplyOutputField, *dir, core.HarnessScopeLocal}, nil
}

// StartWorkflow admits a named workflow run and runs it in the background.
func (w *Worker) StartWorkflow(payload json.RawMessage) DaemonResponse {
	const command = "run_workflow"
	if failure := w.requireCreatedResponse(command); failure != nil {
		return *failure
	}
	var request struct {
		Name         string          `json:"name"`
		Input        json.RawMessage `json:"input"`
		Interrupt    bool            `json:"interrupt"`
		ContinueTurn bool            `json:"continueTurn"`
	}
	_ = json.Unmarshal(payload, &request)
	if strings.TrimSpace(request.Name) == "" {
		return responseFailure(nil, command, "Workflow name is required", nil)
	}
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return responseFailure(nil, command, "named workflows require a daemon-backed agent session", nil)
	}
	host, err := engine.WorkflowHost()
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	host.init()
	definition, err := core.LoadWorkflow(w.Snapshot().CWD, w.Config.AgentDir, request.Name)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if len(request.Input) == 0 {
		request.Input = json.RawMessage("null")
	}
	if err := types.ValidateSerdeJSONNumbers(request.Input); err != nil {
		return responseFailure(nil, command, "invalid workflow input number", nil)
	}
	var input any
	decoder := json.NewDecoder(bytes.NewReader(request.Input))
	decoder.UseNumber()
	if err := decoder.Decode(&input); err != nil {
		return responseFailure(nil, command, "invalid workflow input", nil)
	}
	var memoryApply *workflowMemoryApply
	if definition.HarnessMemory != nil {
		memoryApply, err = w.workflowMemoryTarget(*definition.HarnessMemory, input)
		if err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	contextField := ""
	if definition.InteractiveApplyContextField != nil {
		contextField = *definition.InteractiveApplyContextField
	}
	appliesState := definition.InteractiveApplyContextField != nil || memoryApply != nil
	runs := host.workflows
	w.lockCore()
	session := w.Core.Generation
	queued := appliesState && (w.Core.Busy || w.Core.Compacting)
	runID, deduplicated := runs.Begin(session, request.Name, request.Input)
	if appliesState && !queued && !deduplicated {
		w.Core.Compacting = true
	}
	w.unlockCore()
	receipt := struct {
		Started      bool   `json:"started"`
		Queued       bool   `json:"queued"`
		Deduplicated bool   `json:"deduplicated"`
		RunID        string `json:"runId"`
	}{!deduplicated, queued, deduplicated, runID}
	if deduplicated {
		return responseSuccess(nil, command, receipt)
	}
	if request.Interrupt {
		if err := w.requestAbort(false); err != nil {
			runs.Fail(runID, err.Error())
			if appliesState && !queued {
				w.lockCore()
				w.Core.Compacting = false
				w.unlockCore()
			}
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	task := workflowTask{w: w, host: host, runs: runs, session: session, runID: runID, name: request.Name, input: request.Input, queuedForIdle: queued, appliesState: appliesState, continueTurn: request.ContinueTurn, contextField: contextField, memoryApply: memoryApply}
	go task.run()
	return responseSuccess(nil, command, receipt)
}

type workflowTask struct {
	w             *Worker
	host          *SupervisorChildSessions
	runs          *WorkflowRunRegistry
	session       string
	runID         string
	name          string
	input         any
	queuedForIdle bool
	appliesState  bool
	continueTurn  bool
	contextField  string
	memoryApply   *workflowMemoryApply
}

func (t workflowTask) run() {
	if t.queuedForIdle && !t.awaitIdleAdmission() {
		return
	}
	t.runs.MarkRunning(t.runID)
	value, runErr := t.host.RunWorkflow(context.Background(), t.name, t.input)
	t.complete(value, runErr)
}

func (t workflowTask) complete(value any, runErr error) {
	w := t.w
	w.replacementGate.Lock()
	defer w.replacementGate.Unlock()
	var output json.RawMessage
	if runErr == nil {
		output, runErr = json.Marshal(value)
	}
	w.lockCore()
	if w.Core.Generation != t.session || w.Core.ShutdownRequested {
		w.unlockCore()
		t.runs.Fail(t.runID, "target session changed or closed while workflow was running")
		return
	}
	memoryBackup := ""
	if runErr == nil && t.memoryApply != nil {
		memoryBackup, runErr = workflowMemoryRewrite(output, t.memoryApply.field, func(memories json.RawMessage) (string, error) {
			var decoded any
			_ = json.Unmarshal(memories, &decoded)
			return core.ApplyWorkflowMemories(t.memoryApply.dir, t.memoryApply.scope, decoded)
		})
	}
	if runErr == nil && t.contextField != "" {
		var fields map[string]json.RawMessage
		var summary string
		if json.Unmarshal(output, &fields) != nil || json.Unmarshal(fields[t.contextField], &summary) != nil || strings.TrimSpace(summary) == "" {
			runErr = fmt.Errorf("context rewrite failed: output field %q is empty or invalid", t.contextField)
		}
	}
	description := describeWorkflowResult(t.name, output, runErr, t.contextField, memoryBackup)
	if runErr == nil && description.Summary != nil {
		store := w.Core.Store
		rebuilder, canRebuild := w.Engine.(branchContextRebuilder)
		if store == nil {
			runErr = errors.New("context rewrite failed: session is not saved")
		} else if !canRebuild {
			runErr = errors.New("context rewrite failed: session context cannot be rebuilt")
		} else {
			var compaction map[string]json.RawMessage
			if err := json.Unmarshal(workflowContextCompaction(*description.Summary, t.name), &compaction); err != nil {
				runErr = fmt.Errorf("context rewrite failed: %w", err)
			} else if _, err := store.PersistEntry("compaction", compaction, NowISO()); err != nil {
				runErr = fmt.Errorf("persist context rewrite: %w", err)
			} else {
				entries := store.BranchFileEntries()
				w.unlockCore()
				err := rebuilder.RebuildSessionContext(entries, core.GoalBranchReloadSameTimeline)
				w.lockCore()
				if w.Core.Generation != t.session || w.Core.ShutdownRequested {
					w.unlockCore()
					t.runs.Fail(t.runID, "target session changed or closed while workflow was running")
					return
				}
				if err != nil {
					runErr = fmt.Errorf("rebuild context after rewrite: %w", err)
				}
			}
		}
	}
	description = describeWorkflowResult(t.name, output, runErr, t.contextField, memoryBackup)
	row := map[string]any{"role": "custom", "customType": types.SessionSlashCommandResultCustomType, "content": description.Text, "display": true, "timestamp": uint64(time.Now().UnixMilli()), "details": description.Details}
	if store := w.Core.Store; store != nil {
		fields := make(map[string]json.RawMessage, 4)
		for _, key := range []string{"customType", "content", "display", "details"} {
			fields[key], _ = json.Marshal(row[key])
		}
		_, _ = store.PersistEntry("custom_message", fields, NowISO())
	}
	for _, eventType := range []string{"message_start", "message_end"} {
		if event, err := json.Marshal(map[string]any{"type": eventType, "message": row}); err == nil {
			if payload, err := w.Core.SessionEventPayload(event); err == nil && w.Events != nil {
				w.Events.Send(OutboundFrame{Payload: payload, OutboundType: "session_event"})
			}
		}
	}
	w.unlockCore()
	if t.appliesState {
		w.lockCore()
		if w.Core.Generation == t.session {
			w.Core.Compacting = false
		}
		w.unlockCore()
		w.signalStateChanged()
	}
	if t.continueTurn && runErr == nil {
		w.lockCore()
		queued := w.Core.Generation == t.session && !w.Core.ShutdownRequested
		if queued {
			w.Core.QueuedInputSuspended = false
			enqueueWorkflowContinuation(w.Core, t.runID)
		}
		w.unlockCore()
		if queued {
			w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "workflow_continuation"})
			select {
			case w.Work <- struct{}{}:
			default:
			}
		}
	}
	t.runs.Finish(t.runID, output, runErr)
}

// awaitIdleAdmission waits for an idle session and takes the compaction gate; it fails the run
// when the target session changed first.
func (t workflowTask) awaitIdleAdmission() bool {
	w := t.w
	for {
		w.lockCore()
		if w.Core.Generation != t.session || w.Core.ShutdownRequested {
			w.unlockCore()
			t.runs.Fail(t.runID, "target session changed before workflow admission")
			return false
		}
		if !w.Core.Busy && !w.Core.Compacting {
			w.Core.Compacting = true
			w.unlockCore()
			return true
		}
		changed := w.stateChanged
		w.unlockCore()
		<-changed
	}
}
