package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
)

const defaultAgentMessageMaxChars = 16384

// WorkerCommand is one command accepted by worker.dispatch_hydrated.
type WorkerCommand string

// WorkerCommandHandler names the Rust worker API used to handle a command. Keeping
// this routing contract independent of Worker lets command admission be tested while
// handlers are ported incrementally.
type WorkerCommandHandler string

const (
	WorkerHandlerHandleCreate                            WorkerCommandHandler = "handleCreate"
	WorkerHandlerHandleAttach                            WorkerCommandHandler = "handleAttach"
	WorkerHandlerHandleDetach                            WorkerCommandHandler = "handleDetach"
	WorkerHandlerHandlePrompt                            WorkerCommandHandler = "handlePrompt"
	WorkerHandlerStartWorkflow                           WorkerCommandHandler = "startWorkflow"
	WorkerHandlerWorkflowRunsStatus                      WorkerCommandHandler = "workflowRuns.status"
	WorkerHandlerWorkflowsList                           WorkerCommandHandler = "workflows.list"
	WorkerHandlerHandleQueue                             WorkerCommandHandler = "handleQueue"
	WorkerHandlerHandleAbort                             WorkerCommandHandler = "handleAbort"
	WorkerHandlerHandleAbortAndSendQueued                WorkerCommandHandler = "handleAbortAndSendQueued"
	WorkerHandlerSideQuestionsStart                      WorkerCommandHandler = "sideQuestions.start"
	WorkerHandlerSideQuestionsAbort                      WorkerCommandHandler = "sideQuestions.abort"
	WorkerHandlerHandleCompaction                        WorkerCommandHandler = "handleCompaction"
	WorkerHandlerCompactionAbort                         WorkerCommandHandler = "compaction.abort"
	WorkerHandlerHandleSetAutoCompaction                 WorkerCommandHandler = "handleSetAutoCompaction"
	WorkerHandlerHandleWaitForIdle                       WorkerCommandHandler = "handleWaitForIdle"
	WorkerHandlerHandleWaitForHeadlessCompletion         WorkerCommandHandler = "handleWaitForHeadlessCompletion"
	WorkerHandlerHandleGetState                          WorkerCommandHandler = "handleGetState"
	WorkerHandlerHandleGoalControl                       WorkerCommandHandler = "handleGoalControl"
	WorkerHandlerHandleGetMessages                       WorkerCommandHandler = "handleGetMessages"
	WorkerHandlerHandleGetSessionMessages                WorkerCommandHandler = "handleGetSessionMessages"
	WorkerHandlerHandleGetSessionHeader                  WorkerCommandHandler = "handleGetSessionHeader"
	WorkerHandlerHandleGetSessionStats                   WorkerCommandHandler = "handleGetSessionStats"
	WorkerHandlerHandleGetModelCatalog                   WorkerCommandHandler = "handleGetModelCatalog"
	WorkerHandlerHandleGetQueue                          WorkerCommandHandler = "handleGetQueue"
	WorkerHandlerHandleClearQueue                        WorkerCommandHandler = "handleClearQueue"
	WorkerHandlerHandleAbortAndClearQueue                WorkerCommandHandler = "handleAbortAndClearQueue"
	WorkerHandlerHandleGetLastAssistantText              WorkerCommandHandler = "handleGetLastAssistantText"
	WorkerHandlerHandleGetConnectionState                WorkerCommandHandler = "handleGetConnectionState"
	WorkerHandlerHandleGetMcpConnections                 WorkerCommandHandler = "handleGetMcpConnections"
	WorkerHandlerHandleSetMcpStaticToken                 WorkerCommandHandler = "handleSetMcpStaticToken"
	WorkerHandlerHandleRemoveMcpConnection               WorkerCommandHandler = "handleRemoveMcpConnection"
	WorkerHandlerHandleGetRlmChildren                    WorkerCommandHandler = "handleGetRlmChildren"
	WorkerHandlerHandleGetContextTree                    WorkerCommandHandler = "handleGetContextTree"
	WorkerHandlerHandleGetCommands                       WorkerCommandHandler = "handleGetCommands"
	WorkerHandlerHandleGetResourceSnapshot               WorkerCommandHandler = "handleGetResourceSnapshot"
	WorkerHandlerHandleGetSessionContext                 WorkerCommandHandler = "handleGetSessionContext"
	WorkerHandlerHandleSetSessionContext                 WorkerCommandHandler = "handleSetSessionContext"
	WorkerHandlerHandleSetSessionCwd                     WorkerCommandHandler = "handleSetSessionCwd"
	WorkerHandlerHandleGetSystemPrompt                   WorkerCommandHandler = "handleGetSystemPrompt"
	WorkerHandlerHandlePromptSegments                    WorkerCommandHandler = "handlePromptSegments"
	WorkerHandlerHandleGetToolDefinition                 WorkerCommandHandler = "handleGetToolDefinition"
	WorkerHandlerHandleGetRlmMaxDepthStatus              WorkerCommandHandler = "handleGetRlmMaxDepthStatus"
	WorkerHandlerHandleGetAvailableModels                WorkerCommandHandler = "handleGetAvailableModels"
	WorkerHandlerHandleWorkerDeliverMessage              WorkerCommandHandler = "handleWorkerDeliverMessage"
	WorkerHandlerHandleUpdateSnapshot                    WorkerCommandHandler = "handleUpdateSnapshot"
	WorkerHandlerHandleKill                              WorkerCommandHandler = "handleKill"
	WorkerHandlerHandleShutdown                          WorkerCommandHandler = "handleShutdown"
	WorkerHandlerHandleRename                            WorkerCommandHandler = "handleRename"
	WorkerHandlerHandleMarkAnthropicWarningShown         WorkerCommandHandler = "handleMarkAnthropicWarningShown"
	WorkerHandlerHandleRenameSavedSession                WorkerCommandHandler = "handleRenameSavedSession"
	WorkerHandlerHandleDeleteSavedSession                WorkerCommandHandler = "handleDeleteSavedSession"
	WorkerHandlerHandleReplaceAcpMcpServers              WorkerCommandHandler = "handleReplaceAcpMcpServers"
	WorkerHandlerHandleSetModel                          WorkerCommandHandler = "handleSetModel"
	WorkerHandlerHandleSetThinkingLevel                  WorkerCommandHandler = "handleSetThinkingLevel"
	WorkerHandlerHandleCycleModel                        WorkerCommandHandler = "handleCycleModel"
	WorkerHandlerHandleSetScopedModels                   WorkerCommandHandler = "handleSetScopedModels"
	WorkerHandlerHandleCycleThinkingLevel                WorkerCommandHandler = "handleCycleThinkingLevel"
	WorkerHandlerHandleSetServiceTier                    WorkerCommandHandler = "handleSetServiceTier"
	WorkerHandlerHandleSetTransport                      WorkerCommandHandler = "handleSetTransport"
	WorkerHandlerHandleSetQueueMode                      WorkerCommandHandler = "handleSetQueueMode"
	WorkerHandlerHandleSetAutoRetry                      WorkerCommandHandler = "handleSetAutoRetry"
	WorkerHandlerHandleAbortRetry                        WorkerCommandHandler = "handleAbortRetry"
	WorkerHandlerTreeNavigationGetSessionTree            WorkerCommandHandler = "treeNavigation.getSessionTree"
	WorkerHandlerTreeNavigationGetUserMessagesForForking WorkerCommandHandler = "treeNavigation.getUserMessagesForForking"
	WorkerHandlerTreeNavigationSetSessionEntryLabel      WorkerCommandHandler = "treeNavigation.setSessionEntryLabel"
	WorkerHandlerHandleNavigateTree                      WorkerCommandHandler = "handleNavigateTree"
	WorkerHandlerHandleFork                              WorkerCommandHandler = "handleFork"
	WorkerHandlerTreeNavigationAbort                     WorkerCommandHandler = "treeNavigation.abort"
	WorkerHandlerExportsExportHTML                       WorkerCommandHandler = "exports.exportHTML"
	WorkerHandlerExportsExportJSONL                      WorkerCommandHandler = "exports.exportJSONL"
	WorkerHandlerHandleMutateQueuedMessage               WorkerCommandHandler = "handleMutateQueuedMessage"
	WorkerHandlerHandleResumeQueue                       WorkerCommandHandler = "handleResumeQueue"
	WorkerHandlerHandleFactoryActivity                   WorkerCommandHandler = "handleFactoryActivity"
	WorkerHandlerHandleExecuteBash                       WorkerCommandHandler = "handleExecuteBash"
	WorkerHandlerHandleExecuteBashAndWait                WorkerCommandHandler = "handleExecuteBashAndWait"
	WorkerHandlerHandleAbortBash                         WorkerCommandHandler = "handleAbortBash"
	WorkerHandlerHandleKernelBashActivity                WorkerCommandHandler = "handleKernelBashActivity"
	WorkerHandlerHandleAppendCustomMessage               WorkerCommandHandler = "handleAppendCustomMessage"
	WorkerHandlerHandleRestoreNextTurn                   WorkerCommandHandler = "handleRestoreNextTurn"
	WorkerHandlerHandleRestoreActions                    WorkerCommandHandler = "handleRestoreActions"
	WorkerHandlerHandleRefine                            WorkerCommandHandler = "handleRefine"
	WorkerHandlerHandleReload                            WorkerCommandHandler = "handleReload"
	WorkerHandlerHandleCancelRlmChild                    WorkerCommandHandler = "handleCancelRlmChild"
	WorkerHandlerHandleDeleteRlmSubagent                 WorkerCommandHandler = "handleDeleteRlmSubagent"
	WorkerHandlerHandleSetRlmMaxDepth                    WorkerCommandHandler = "handleSetRlmMaxDepth"
	WorkerHandlerHandleAcquireSessionInputPause          WorkerCommandHandler = "handleAcquireSessionInputPause"
	WorkerHandlerHandleReleaseSessionInputPause          WorkerCommandHandler = "handleReleaseSessionInputPause"
	WorkerHandlerHandleCancelPromptAdmission             WorkerCommandHandler = "handleCancelPromptAdmission"
	WorkerHandlerHandleNewSession                        WorkerCommandHandler = "handleNewSession"
	WorkerHandlerHandleSwitchSession                     WorkerCommandHandler = "handleSwitchSession"
	WorkerHandlerHandleImportJSONL                       WorkerCommandHandler = "handleImportJSONL"
	WorkerHandlerHandleAgentMessagesStatus               WorkerCommandHandler = "handleAgentMessagesStatus"
	WorkerHandlerHandleAgentMessagesPause                WorkerCommandHandler = "handleAgentMessagesPause"
	WorkerHandlerHandleAgentMessagesResume               WorkerCommandHandler = "handleAgentMessagesResume"
	WorkerHandlerHandleAgentMessagesClear                WorkerCommandHandler = "handleAgentMessagesClear"
	WorkerHandlerHandleCronList                          WorkerCommandHandler = "handleCronList"
	WorkerHandlerHandleHeartbeatsList                    WorkerCommandHandler = "handleHeartbeatsList"
	WorkerHandlerHandleHeartbeatManage                   WorkerCommandHandler = "handleHeartbeatManage"
	WorkerHandlerHandleCronAdd                           WorkerCommandHandler = "handleCronAdd"
	WorkerHandlerHandleCronCancel                        WorkerCommandHandler = "handleCronCancel"
	WorkerHandlerHandleHeartbeatParse                    WorkerCommandHandler = "handleHeartbeatParse"
	WorkerHandlerHandleHeartbeatGet                      WorkerCommandHandler = "handleHeartbeatGet"
	WorkerHandlerHandleHeartbeatSet                      WorkerCommandHandler = "handleHeartbeatSet"
	WorkerHandlerHandleHeartbeatUpdate                   WorkerCommandHandler = "handleHeartbeatUpdate"
)

var workerCommandHandlers = map[WorkerCommand]WorkerCommandHandler{
	"create":                        WorkerHandlerHandleCreate,
	"attach":                        WorkerHandlerHandleAttach,
	"detach":                        WorkerHandlerHandleDetach,
	"prompt":                        WorkerHandlerHandlePrompt,
	"run_workflow":                  WorkerHandlerStartWorkflow,
	"get_workflow_run":              WorkerHandlerWorkflowRunsStatus,
	"list_workflows":                WorkerHandlerWorkflowsList,
	"prompt_and_wait":               WorkerHandlerHandlePrompt,
	"steer":                         WorkerHandlerHandleQueue,
	"follow_up":                     WorkerHandlerHandleQueue,
	"abort":                         WorkerHandlerHandleAbort,
	"abort_and_send_queued":         WorkerHandlerHandleAbortAndSendQueued,
	"start_side_question":           WorkerHandlerSideQuestionsStart,
	"abort_side_question":           WorkerHandlerSideQuestionsAbort,
	"compact":                       WorkerHandlerHandleCompaction,
	"abort_compaction":              WorkerHandlerCompactionAbort,
	"set_auto_compaction":           WorkerHandlerHandleSetAutoCompaction,
	"wait_for_idle":                 WorkerHandlerHandleWaitForIdle,
	"wait_for_headless_completion":  WorkerHandlerHandleWaitForHeadlessCompletion,
	"get_state":                     WorkerHandlerHandleGetState,
	"goal_control":                  WorkerHandlerHandleGoalControl,
	"get_messages":                  WorkerHandlerHandleGetMessages,
	"get_session_messages":          WorkerHandlerHandleGetSessionMessages,
	"get_session_header":            WorkerHandlerHandleGetSessionHeader,
	"get_session_stats":             WorkerHandlerHandleGetSessionStats,
	"get_model_catalog":             WorkerHandlerHandleGetModelCatalog,
	"get_queue":                     WorkerHandlerHandleGetQueue,
	"clear_queue":                   WorkerHandlerHandleClearQueue,
	"abort_and_clear_queue":         WorkerHandlerHandleAbortAndClearQueue,
	"get_last_assistant_text":       WorkerHandlerHandleGetLastAssistantText,
	"get_connection_state":          WorkerHandlerHandleGetConnectionState,
	"get_mcp_connections":           WorkerHandlerHandleGetMcpConnections,
	"set_mcp_static_token":          WorkerHandlerHandleSetMcpStaticToken,
	"remove_mcp_connection":         WorkerHandlerHandleRemoveMcpConnection,
	"get_rlm_children":              WorkerHandlerHandleGetRlmChildren,
	"get_context_tree":              WorkerHandlerHandleGetContextTree,
	"get_commands":                  WorkerHandlerHandleGetCommands,
	"get_resource_snapshot":         WorkerHandlerHandleGetResourceSnapshot,
	"get_session_context":           WorkerHandlerHandleGetSessionContext,
	"set_session_context":           WorkerHandlerHandleSetSessionContext,
	"set_session_cwd":               WorkerHandlerHandleSetSessionCwd,
	"get_system_prompt":             WorkerHandlerHandleGetSystemPrompt,
	"session_prompt_segments":       WorkerHandlerHandlePromptSegments,
	"get_tool_definition":           WorkerHandlerHandleGetToolDefinition,
	"get_rlm_max_depth_status":      WorkerHandlerHandleGetRlmMaxDepthStatus,
	"get_available_models":          WorkerHandlerHandleGetAvailableModels,
	"worker_deliver_message":        WorkerHandlerHandleWorkerDeliverMessage,
	"update_snapshot":               WorkerHandlerHandleUpdateSnapshot,
	"kill":                          WorkerHandlerHandleKill,
	"shutdown":                      WorkerHandlerHandleShutdown,
	"rename":                        WorkerHandlerHandleRename,
	"set_session_name":              WorkerHandlerHandleRename,
	"mark_anthropic_warning_shown":  WorkerHandlerHandleMarkAnthropicWarningShown,
	"rename_saved_session":          WorkerHandlerHandleRenameSavedSession,
	"delete_saved_session":          WorkerHandlerHandleDeleteSavedSession,
	"replace_acp_mcp_servers":       WorkerHandlerHandleReplaceAcpMcpServers,
	"set_model":                     WorkerHandlerHandleSetModel,
	"set_thinking_level":            WorkerHandlerHandleSetThinkingLevel,
	"cycle_model":                   WorkerHandlerHandleCycleModel,
	"set_scoped_models":             WorkerHandlerHandleSetScopedModels,
	"cycle_thinking_level":          WorkerHandlerHandleCycleThinkingLevel,
	"set_service_tier":              WorkerHandlerHandleSetServiceTier,
	"set_transport":                 WorkerHandlerHandleSetTransport,
	"set_steering_mode":             WorkerHandlerHandleSetQueueMode,
	"set_follow_up_mode":            WorkerHandlerHandleSetQueueMode,
	"set_auto_retry":                WorkerHandlerHandleSetAutoRetry,
	"abort_retry":                   WorkerHandlerHandleAbortRetry,
	"get_session_tree":              WorkerHandlerTreeNavigationGetSessionTree,
	"get_user_messages_for_forking": WorkerHandlerTreeNavigationGetUserMessagesForForking,
	"set_session_entry_label":       WorkerHandlerTreeNavigationSetSessionEntryLabel,
	"navigate_tree":                 WorkerHandlerHandleNavigateTree,
	"fork":                          WorkerHandlerHandleFork,
	"abort_branch_summary":          WorkerHandlerTreeNavigationAbort,
	"export_html":                   WorkerHandlerExportsExportHTML,
	"export_jsonl":                  WorkerHandlerExportsExportJSONL,
	"mutate_queued_message":         WorkerHandlerHandleMutateQueuedMessage,
	"resume_queue":                  WorkerHandlerHandleResumeQueue,
	"factory_activity":              WorkerHandlerHandleFactoryActivity,
	"execute_bash":                  WorkerHandlerHandleExecuteBash,
	"execute_bash_and_wait":         WorkerHandlerHandleExecuteBashAndWait,
	"abort_bash":                    WorkerHandlerHandleAbortBash,
	"list_kernel_bash":              WorkerHandlerHandleKernelBashActivity,
	"tail_kernel_bash":              WorkerHandlerHandleKernelBashActivity,
	"kill_kernel_bash":              WorkerHandlerHandleKernelBashActivity,
	"append_custom_message":         WorkerHandlerHandleAppendCustomMessage,
	"restore_next_turn":             WorkerHandlerHandleRestoreNextTurn,
	"restore_actions":               WorkerHandlerHandleRestoreActions,
	"refine":                        WorkerHandlerHandleRefine,
	"reload":                        WorkerHandlerHandleReload,
	"cancel_rlm_child":              WorkerHandlerHandleCancelRlmChild,
	"delete_rlm_subagent":           WorkerHandlerHandleDeleteRlmSubagent,
	"set_rlm_max_depth":             WorkerHandlerHandleSetRlmMaxDepth,
	"acquire_session_input_pause":   WorkerHandlerHandleAcquireSessionInputPause,
	"release_session_input_pause":   WorkerHandlerHandleReleaseSessionInputPause,
	"cancel_prompt_admission":       WorkerHandlerHandleCancelPromptAdmission,
	"new_session":                   WorkerHandlerHandleNewSession,
	"switch_session":                WorkerHandlerHandleSwitchSession,
	"import_jsonl":                  WorkerHandlerHandleImportJSONL,
	"agent_messages_status":         WorkerHandlerHandleAgentMessagesStatus,
	"agent_messages_pause":          WorkerHandlerHandleAgentMessagesPause,
	"agent_messages_resume":         WorkerHandlerHandleAgentMessagesResume,
	"agent_messages_clear":          WorkerHandlerHandleAgentMessagesClear,
	"cron_list":                     WorkerHandlerHandleCronList,
	"heartbeats_list":               WorkerHandlerHandleHeartbeatsList,
	"heartbeat_manage":              WorkerHandlerHandleHeartbeatManage,
	"cron_add":                      WorkerHandlerHandleCronAdd,
	"cron_cancel":                   WorkerHandlerHandleCronCancel,
	"heartbeat_parse":               WorkerHandlerHandleHeartbeatParse,
	"heartbeat_get":                 WorkerHandlerHandleHeartbeatGet,
	"heartbeat_set":                 WorkerHandlerHandleHeartbeatSet,
	"heartbeat_update":              WorkerHandlerHandleHeartbeatUpdate,
}

// RouteWorkerCommand resolves the exact wire command and rejects unknown names.
func RouteWorkerCommand(command string) (WorkerCommandHandler, bool) {
	handler, ok := workerCommandHandlers[WorkerCommand(command)]
	return handler, ok
}

// clearedAgentMessageBounceText explains that a queued delivery was removed.
func clearedAgentMessageBounceText(receiver, message string) string {
	const opening = "Your agent message was cleared from "
	const ending = "'s queue before delivery: "
	receiverBudget := defaultAgentMessageMaxChars - len([]rune(opening)) - len([]rune(ending))
	receiverRunes := []rune(receiver)
	if len(receiverRunes) > receiverBudget {
		receiverRunes = receiverRunes[:receiverBudget]
	}
	prefix := opening + string(receiverRunes) + ending
	budget := defaultAgentMessageMaxChars - len([]rune(prefix))
	body := []rune(message)
	if len(body) > budget {
		body = body[:budget]
	}
	return prefix + string(body)
}

// transcriptPage decodes the optional display-transcript page of a command payload.
func transcriptPage(payload json.RawMessage) *TranscriptPage {
	var envelope struct {
		Page json.RawMessage `json:"page"`
	}
	if json.Unmarshal(payload, &envelope) != nil || len(envelope.Page) == 0 {
		return nil
	}
	var tag struct {
		From  string  `json:"from"`
		Limit *uint64 `json:"limit"`
	}
	if json.Unmarshal(envelope.Page, &tag) != nil || tag.Limit == nil {
		return nil
	}
	page := TranscriptPage{From: tag.From, Limit: int(min(*tag.Limit, math.MaxInt))}
	switch page.From {
	case "start":
		var bounds struct {
			After *string `json:"after"`
			Until *string `json:"until"`
		}
		if json.Unmarshal(envelope.Page, &bounds) != nil {
			return nil
		}
		page.After, page.Until = bounds.After, bounds.Until
	case "end":
		var bounds struct {
			Before *string `json:"before"`
		}
		if json.Unmarshal(envelope.Page, &bounds) != nil {
			return nil
		}
		page.Before = bounds.Before
	default:
		return nil
	}
	return &page
}

// ReadsHistory reports whether the requested page can reach an unloaded history prefix.
func (page TranscriptPage) ReadsHistory() bool {
	return page.From != "end" || page.Before != nil
}

// workflowContextCompaction returns the durable compaction record for a workflow rewrite.
func workflowContextCompaction(summary, name string) json.RawMessage {
	value := struct {
		Summary          string `json:"summary"`
		FirstKeptEntryID string `json:"firstKeptEntryId"`
		TokensBefore     int    `json:"tokensBefore"`
		Details          struct {
			ReadFiles     []string `json:"readFiles"`
			ModifiedFiles []string `json:"modifiedFiles"`
		} `json:"details"`
		FromHook           bool   `json:"fromHook"`
		CustomInstructions string `json:"customInstructions"`
	}{Summary: summary, FirstKeptEntryID: "", TokensBefore: 0, FromHook: false, CustomInstructions: fmt.Sprintf("Context rewritten by workflow %s", name)}
	value.Details.ReadFiles = []string{}
	value.Details.ModifiedFiles = []string{}
	encoded, _ := json.Marshal(value)
	return encoded
}

// DispatchCommand executes the worker commands whose Go handlers are ported.
func (w *Worker) HandleGoalControl(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "goal_control"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return responseFailure(nil, command, "invalid goal control payload", nil)
	}
	var operation string
	if err := json.Unmarshal(fields["op"], &operation); err != nil {
		return responseFailure(nil, command, "goal_control op must be get, pause, resume, update, or stop", nil)
	}
	switch operation {
	case "get", "pause", "resume", "update", "stop":
	default:
		return responseFailure(nil, command, "goal_control op must be get, pause, resume, update, or stop", nil)
	}
	engine, ok := w.Engine.(interface {
		ControlGoal(context.Context, GoalControlRequest) (GoalControlOutcome, error)
	})
	if !ok {
		return responseFailure(nil, command, "goal control is not available", nil)
	}
	request := GoalControlRequest{Operation: operation}
	if operation == "update" {
		if raw := fields["objective"]; len(raw) > 0 && string(raw) != "null" {
			var objective string
			if json.Unmarshal(raw, &objective) == nil {
				request.Objective = &objective
			}
		}
		if raw := fields["tokenBudget"]; len(raw) > 0 && string(raw) != "null" {
			var tokenBudget uint64
			if json.Unmarshal(raw, &tokenBudget) == nil {
				request.TokenBudget = &tokenBudget
			}
		}
	}
	type result struct {
		outcome GoalControlOutcome
		err     error
	}
	completed := make(chan result, 1)
	go func() {
		outcome, err := engine.ControlGoal(ctx, request)
		completed <- result{outcome: outcome, err: err}
	}()
	select {
	case <-ctx.Done():
		return responseFailure(nil, command, ctx.Err().Error(), nil)
	case value := <-completed:
		if value.err != nil {
			return responseFailure(nil, command, value.err.Error(), nil)
		}
		if len(value.outcome.Response) == 0 {
			return responseFailure(nil, command, "goal control returned no response", nil)
		}
		if value.outcome.GoalUpdate != nil {
			event, err := json.Marshal(map[string]any{"type": "goal_update", "goal": *value.outcome.GoalUpdate})
			if err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
			w.Events.Send(SessionEventFrame(event))
		}
		return responseSuccess(nil, command, value.outcome.Response)
	}
}

func workerCommandObject(payload json.RawMessage, command, description string) (map[string]any, *DaemonResponse) {
	var object map[string]any
	if err := json.Unmarshal(payload, &object); err != nil {
		failure := responseFailure(nil, command, fmt.Sprintf("invalid %s payload", description), nil)
		return nil, &failure
	}
	if object == nil {
		object = make(map[string]any)
	}
	return object, nil
}

func workerHandlerResponse(command string, result map[string]any) DaemonResponse {
	if success, _ := result["success"].(bool); !success {
		return responseFailure(nil, command, fmt.Sprint(result["error"]), nil)
	}
	return responseSuccess(nil, command, result["data"])
}

func (w *Worker) DispatchCommand(ctx context.Context, command string, payload json.RawMessage) DaemonResponse {
	handler, ok := RouteWorkerCommand(command)
	if !ok {
		return responseFailure(nil, command, fmt.Sprintf("Unknown worker command: %s", command), nil)
	}
	switch handler {
	case WorkerHandlerHandleAttach:
		return w.HandleAttach(payload)
	case WorkerHandlerHandleDetach:
		return w.HandleDetach(payload)
	case WorkerHandlerHandleCreate:
		return w.HandleCreate(ctx, payload)
	case WorkerHandlerHandleGoalControl:
		return w.HandleGoalControl(ctx, payload)
	case WorkerHandlerHandlePrompt:
		return w.HandlePrompt(payload, command == "prompt_and_wait")
	case WorkerHandlerSideQuestionsStart:
		return w.HandleSideQuestionStart(payload)
	case WorkerHandlerSideQuestionsAbort:
		return w.HandleSideQuestionAbort(payload)
	case WorkerHandlerHandleQueue:
		lane := LaneSteering
		if command == "follow_up" {
			lane = LaneFollowUp
		}
		return w.HandleQueue(payload, lane)
	case WorkerHandlerHandleMutateQueuedMessage:
		var message map[string]any
		decoder := json.NewDecoder(bytes.NewReader(payload))
		decoder.UseNumber()
		if !json.Valid(payload) || decoder.Decode(&message) != nil {
			return responseFailure(nil, command, "invalid queued message payload", nil)
		}
		return workerHandlerResponse(command, w.HandleMutateQueuedMessage(message))
	case WorkerHandlerHandleRefine:
		request, failure := workerCommandObject(payload, command, "refine")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.HandleRefine(request))
	case WorkerHandlerHandleCronList:
		request, failure := workerCommandObject(payload, command, "cron list")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleCronList(request))
	case WorkerHandlerHandleHeartbeatsList:
		return workerHandlerResponse(command, w.handleHeartbeatsList())
	case WorkerHandlerHandleHeartbeatManage:
		request, failure := workerCommandObject(payload, command, "heartbeat manage")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleHeartbeatManage(request))
	case WorkerHandlerHandleCronAdd:
		request, failure := workerCommandObject(payload, command, "cron add")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleCronAdd(request))
	case WorkerHandlerHandleCronCancel:
		request, failure := workerCommandObject(payload, command, "cron cancel")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleCronCancel(request))
	case WorkerHandlerHandleHeartbeatParse:
		request, failure := workerCommandObject(payload, command, "heartbeat parse")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleHeartbeatParse(request))
	case WorkerHandlerHandleHeartbeatGet:
		request, failure := workerCommandObject(payload, command, "heartbeat get")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleHeartbeatGet(request))
	case WorkerHandlerHandleHeartbeatSet:
		request, failure := workerCommandObject(payload, command, "heartbeat set")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleHeartbeatSet(request))
	case WorkerHandlerHandleHeartbeatUpdate:
		request, failure := workerCommandObject(payload, command, "heartbeat update")
		if failure != nil {
			return *failure
		}
		return workerHandlerResponse(command, w.handleHeartbeatUpdate(request))
	case WorkerHandlerHandleAbort:
		return w.HandleAbort()
	case WorkerHandlerHandleAbortAndSendQueued:
		return w.HandleAbortAndSendQueued()
	case WorkerHandlerHandleWaitForIdle:
		return w.HandleWaitForIdleWithPayload(ctx, payload)
	case WorkerHandlerHandleClearQueue:
		return w.HandleClearQueue()
	case WorkerHandlerHandleGetQueue:
		return w.HandleGetQueue()
	case WorkerHandlerHandleResumeQueue:
		return w.HandleResumeQueue()
	case WorkerHandlerHandleFactoryActivity:
		return w.HandleFactoryActivity(ctx, payload)
	case WorkerHandlerHandleSetQueueMode:
		return w.HandleSetQueueMode(command, payload)
	case WorkerHandlerHandleShutdown:
		return w.HandleShutdown(ctx, payload)
	case WorkerHandlerHandleUpdateSnapshot:
		return w.HandleUpdateSnapshot()
	case WorkerHandlerHandleRename:
		return w.HandleRename(command, payload)
	case WorkerHandlerHandleRenameSavedSession:
		return w.HandleRenameSavedSession(payload)
	case WorkerHandlerHandleDeleteSavedSession:
		return w.HandleDeleteSavedSession(payload)
	case WorkerHandlerHandleGetLastAssistantText:
		return w.HandleGetLastAssistantText()
	case WorkerHandlerHandleGetSessionHeader:
		return w.HandleGetSessionHeader()
	case WorkerHandlerHandleGetSessionStats:
		return w.HandleGetSessionStats()
	case WorkerHandlerHandleGetMessages:
		return w.HandleGetMessages(payload)
	case WorkerHandlerHandleGetSessionMessages:
		return w.HandleGetSessionMessages(payload)
	case WorkerHandlerHandleGetState:
		return w.HandleGetState()
	case WorkerHandlerHandleGetRlmMaxDepthStatus:
		return w.HandleGetRLMMaxDepthStatus()
	case WorkerHandlerHandleCancelRlmChild:
		return w.HandleCancelRLMChild(payload)
	case WorkerHandlerHandleDeleteRlmSubagent:
		return w.HandleDeleteRLMSubagent(payload)
	case WorkerHandlerHandleSetRlmMaxDepth:
		return w.HandleSetRLMMaxDepth(payload)
	case WorkerHandlerHandleGetConnectionState:
		return w.HandleGetConnectionState()
	case WorkerHandlerHandleGetRlmChildren:
		w.lockCore()
		eventSequence := uint64(0)
		var parentID *string
		if w.Core != nil {
			eventSequence = w.Core.LastEventSequence
			if w.Core.RLMChildID != nil {
				value := *w.Core.RLMChildID
				parentID = &value
			}
		}
		w.unlockCore()
		return workerStateGetterResponse(w.workerStateGetters().GetRLMChildren(ctx, eventSequence, parentID))
	case WorkerHandlerHandleGetCommands:
		return workerStateGetterResponse(w.workerStateGetters().GetCommands(ctx))
	case WorkerHandlerHandleGetResourceSnapshot:
		return workerStateGetterResponse(w.workerStateGetters().GetResourceSnapshot(ctx))
	case WorkerHandlerHandleGetSystemPrompt:
		return workerStateGetterResponse(w.workerStateGetters().GetSystemPrompt(ctx))
	case WorkerHandlerHandlePromptSegments:
		request, failure := workerCommandObject(payload, command, "prompt segments")
		if failure != nil {
			return *failure
		}
		var edit json.RawMessage
		if value, ok := request["edit"]; ok {
			rawEdit, err := json.Marshal(value)
			if err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
			edit = rawEdit
		}
		return workerStateGetterResponse(w.workerStateGetters().PromptSegments(ctx, edit))
	case WorkerHandlerHandleGetToolDefinition:
		request, failure := workerCommandObject(payload, command, "tool definition")
		if failure != nil {
			return *failure
		}
		name, _ := request["name"].(string)
		return workerStateGetterResponse(w.workerStateGetters().GetToolDefinition(ctx, name))
	case WorkerHandlerHandleSetAutoCompaction:
		return w.HandleSetAutoCompaction(payload)
	case WorkerHandlerHandleCompaction:
		return w.HandleCompaction(ctx, payload)
	case WorkerHandlerCompactionAbort:
		return w.HandleAbortCompaction()
	case WorkerHandlerHandleSetAutoRetry:
		return w.HandleSetAutoRetry(payload)
	case WorkerHandlerHandleAbortRetry:
		return w.HandleAbortRetry()
	case WorkerHandlerHandleAbortBash:
		return w.HandleAbortBash()
	case WorkerHandlerHandleKernelBashActivity:
		return w.HandleKernelBashActivity(ctx, command, payload)
	case WorkerHandlerHandleWaitForHeadlessCompletion:
		return w.HandleWaitForHeadlessCompletionWithPayload(ctx, payload)
	case WorkerHandlerHandleMarkAnthropicWarningShown:
		return w.HandleMarkAnthropicWarningShown()
	case WorkerHandlerHandleGetSessionContext:
		return w.HandleGetSessionContext()
	case WorkerHandlerHandleSetSessionContext:
		return w.HandleSetSessionContext(payload)
	case WorkerHandlerTreeNavigationGetSessionTree:
		return w.HandleGetSessionTree()
	case WorkerHandlerTreeNavigationGetUserMessagesForForking:
		return w.HandleGetUserMessagesForForking()
	case WorkerHandlerTreeNavigationSetSessionEntryLabel:
		return w.HandleSetSessionEntryLabel(payload)
	case WorkerHandlerHandleNavigateTree:
		return w.HandleNavigateTree(ctx, payload)
	case WorkerHandlerTreeNavigationAbort:
		if err := w.AbortBranchSummary(); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
		return responseSuccess(nil, command, nil)
	case WorkerHandlerHandleAppendCustomMessage:
		var message map[string]any
		if err := json.Unmarshal(payload, &message); err != nil {
			return responseFailure(nil, command, "invalid custom message payload", nil)
		}
		return workerHandlerResponse(command, w.HandleAppendCustomMessage(message))
	case WorkerHandlerHandleRestoreNextTurn:
		var message map[string]any
		if err := json.Unmarshal(payload, &message); err != nil {
			return responseFailure(nil, command, "invalid restore next turn payload", nil)
		}
		return workerHandlerResponse(command, w.HandleRestoreNextTurn(message))
	case WorkerHandlerHandleRestoreActions:
		var message map[string]any
		if err := json.Unmarshal(payload, &message); err != nil {
			return responseFailure(nil, command, "invalid restore actions payload", nil)
		}
		return workerHandlerResponse(command, w.HandleRestoreActions(message))
	case WorkerHandlerHandleReload:
		return workerHandlerResponse(command, w.HandleReload())
	case WorkerHandlerHandleAbortAndClearQueue:
		return w.HandleAbortAndClearQueue()
	case WorkerHandlerHandleAgentMessagesStatus:
		return w.HandleAgentMessagesStatus()
	case WorkerHandlerHandleAgentMessagesPause:
		return w.HandleAgentMessagesPause()
	case WorkerHandlerHandleAgentMessagesResume:
		return w.HandleAgentMessagesResume()
	case WorkerHandlerHandleAgentMessagesClear:
		return w.HandleAgentMessagesClear()
	case WorkerHandlerHandleGetModelCatalog:
		return w.HandleGetModelCatalog()
	case WorkerHandlerHandleGetAvailableModels:
		return w.HandleGetAvailableModels()
	case WorkerHandlerHandleSetModel:
		return w.HandleSetModel(payload)
	case WorkerHandlerHandleSetThinkingLevel:
		return w.HandleSetThinkingLevel(payload)
	case WorkerHandlerHandleGetMcpConnections:
		return w.HandleGetMCPConnections()
	case WorkerHandlerHandleSetMcpStaticToken:
		return w.HandleSetMCPStaticToken(payload)
	case WorkerHandlerHandleRemoveMcpConnection:
		return w.HandleRemoveMCPConnection(payload)
	case WorkerHandlerHandleReplaceAcpMcpServers:
		return w.HandleReplaceAcpMcpServers(payload)
	case WorkerHandlerHandleKill:
		return w.HandleKill(ctx, payload)
	case WorkerHandlerHandleSetScopedModels:
		return w.HandleSetScopedModels(payload)
	case WorkerHandlerHandleSetTransport:
		return w.HandleSetTransport(payload)
	case WorkerHandlerHandleCycleThinkingLevel:
		return w.HandleCycleThinkingLevel()
	case WorkerHandlerHandleSetServiceTier:
		return w.HandleSetServiceTier(payload)
	case WorkerHandlerHandleCycleModel:
		return w.HandleCycleModel(payload)
	case WorkerHandlerHandleExecuteBash:
		return w.HandleExecuteBash(payload)
	case WorkerHandlerHandleExecuteBashAndWait:
		return w.HandleExecuteBashAndWait(payload)
	case WorkerHandlerHandleAcquireSessionInputPause:
		return w.HandleAcquireSessionInputPause(payload)
	case WorkerHandlerHandleReleaseSessionInputPause:
		return w.HandleReleaseSessionInputPause(payload)
	case WorkerHandlerHandleCancelPromptAdmission:
		return w.HandleCancelPromptAdmission(payload)
	case WorkerHandlerHandleWorkerDeliverMessage:
		return w.HandleWorkerDeliverMessage(payload)
	case WorkerHandlerHandleNewSession:
		return w.HandleNewSession(ctx, payload)
	case WorkerHandlerHandleSwitchSession:
		return w.HandleSwitchSession(ctx, payload)
	case WorkerHandlerHandleImportJSONL:
		return w.HandleImportJSONL(ctx, payload)
	case WorkerHandlerHandleSetSessionCwd:
		return w.HandleSetSessionCWD(ctx, payload)
	case WorkerHandlerHandleFork:
		return w.HandleFork(ctx, payload)
	case WorkerHandlerExportsExportHTML:
		return w.HandleExportHTML(ctx, payload)
	case WorkerHandlerExportsExportJSONL:
		return w.HandleExportJSONL(payload)
	case WorkerHandlerHandleGetContextTree:
		return w.HandleGetContextTree()
	case WorkerHandlerWorkflowRunsStatus:
		return w.HandleWorkflowRunStatus(payload)
	case WorkerHandlerWorkflowsList:
		return w.HandleListWorkflows()
	case WorkerHandlerStartWorkflow:
		return w.StartWorkflow(payload)
	default:
		return responseFailure(nil, command, fmt.Sprintf("worker command %q has no Go handler", command), nil)
	}
}
