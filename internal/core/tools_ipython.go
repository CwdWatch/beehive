package core

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

var ImageMIMETypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp"}
var VideoMIMETypes = []string{"video/mp4", "video/webm"}

type KernelErrorInfo struct {
	Ename     string   `json:"ename"`
	Evalue    string   `json:"evalue"`
	Traceback []string `json:"traceback"`
}
type KernelAttachment struct {
	MimeType string  `json:"mimeType"`
	Data     string  `json:"data"`
	Path     *string `json:"path,omitempty"`
}
type ExecuteStatus string

const (
	ExecuteStatusOK      ExecuteStatus = "ok"
	ExecuteStatusError   ExecuteStatus = "error"
	ExecuteStatusAborted ExecuteStatus = "aborted"
)

type ExecuteResult struct {
	Status             ExecuteStatus            `json:"status"`
	Stdout             string                   `json:"stdout"`
	Stderr             string                   `json:"stderr"`
	Result             *string                  `json:"result,omitempty"`
	Diffs              []KernelDiffDisplay      `json:"diffs,omitempty"`
	Attachments        []KernelAttachment       `json:"attachments,omitempty"`
	SentAgentMessages  []KernelSentAgentMessage `json:"sentAgentMessages,omitempty"`
	BashCommands       *KernelBashCommands      `json:"bashCommands,omitempty"`
	TranscriptReads    []json.RawMessage        `json:"transcriptReads,omitempty"`
	ReleaseToolOutputs json.RawMessage          `json:"releaseToolOutputs,omitempty"`
	ContextNote        *string                  `json:"contextNote,omitempty"`
	BackgroundOutput   *string                  `json:"backgroundOutput,omitempty"`
	EndedTurn          bool                     `json:"endedTurn,omitempty"`
	Error              *KernelErrorInfo         `json:"error,omitempty"`
	DurationMS         *uint64                  `json:"durationMs,omitempty"`
	TimedOutAfterMS    *uint64                  `json:"timedOutAfterMs,omitempty"`
}

func ImageBlocksFromAttachments(a []KernelAttachment) []ToolContentBlock {
	var out []ToolContentBlock
	for _, v := range a {
		for _, m := range ImageMIMETypes {
			if v.MimeType == m {
				out = append(out, ToolContentBlock{Type: "image", Data: v.Data, MimeType: v.MimeType})
				break
			}
		}
	}
	return out
}
func VideoBlocksFromAttachments(a []KernelAttachment) []ToolContentBlock {
	var out []ToolContentBlock
	for _, v := range a {
		for _, m := range VideoMIMETypes {
			if v.MimeType == m {
				out = append(out, ToolContentBlock{Type: "video", Data: v.Data, MimeType: v.MimeType})
				break
			}
		}
	}
	return out
}

const PythonReplTimeoutMaxSeconds uint64 = 180

const IpythonToolDescription = "Execute Python code in a persistent Python REPL. Top-level `await` is supported. Variables, imports, and loaded data persist across calls, and are revived on a best-effort basis when a session is resumed (objects that cannot be serialized are dropped and reported). Run shell commands with `bash('cmd')` / `await bash('cmd')`. Project imports, tests, scripts, CLIs, and dependency checks should run through the target project's own environment."

// TimeoutArgMS reads the model's timeout in seconds, truncating and clamping it to 1..=180.
func TimeoutArgMS(params map[string]any) *uint64 {
	var value float64
	switch number := params["timeout"].(type) {
	case float64:
		value = number
	case float32:
		value = float64(number)
	case int:
		value = float64(number)
	case int64:
		value = float64(number)
	case uint64:
		value = float64(number)
	case json.Number:
		parsed, err := number.Float64()
		if err != nil {
			return nil
		}
		value = parsed
	default:
		return nil
	}
	seconds := uint64(1)
	if value >= float64(PythonReplTimeoutMaxSeconds) {
		seconds = PythonReplTimeoutMaxSeconds
	} else if value >= 1 {
		seconds = uint64(value)
	}
	ms := seconds * 1000
	return &ms
}

func humanizePythonTimeout(ms uint64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms%1000 == 0 {
		return fmt.Sprintf("%ds", ms/1000)
	}
	return fmt.Sprintf("%d.%03ds", ms/1000, ms%1000)
}

func pythonTimeoutMessage(ms uint64, restarted bool) string {
	message := fmt.Sprintf("This cell was interrupted after %s: long blocking work stops the session. Make it non-blocking: start the work as a task (`task = asyncio.create_task(...)`; wrap blocking libraries with `asyncio.to_thread`) and end your turn; a `[task-done]` notification wakes you, then read `task.result()`. Run shell commands with `bash()`. A cell that legitimately needs longer can pass a larger `timeout` (max 180 s), but long work belongs in tasks.", humanizePythonTimeout(ms))
	if restarted {
		message += " The cell did not stop on the interrupt, so the kernel was restarted."
	}
	return message
}

// FormatExecuteText composes the model-visible text for a kernel result.
func FormatExecuteText(result ExecuteResult, backgroundOutput *string, kernelRestarted bool) string {
	text := result.Stdout
	appendPart := func(part string) {
		if text != "" {
			text += "\n"
		}
		text += part
	}
	if result.Stderr != "" {
		appendPart(result.Stderr)
	}
	if result.Result != nil {
		appendPart(*result.Result)
	}
	if result.TimedOutAfterMS != nil {
		appendPart(pythonTimeoutMessage(*result.TimedOutAfterMS, kernelRestarted))
	} else if result.Status == ExecuteStatusError && result.Error != nil {
		traceback := strings.Join(result.Error.Traceback, "\n")
		if traceback == "" {
			traceback = result.Error.Ename
			if result.Error.Evalue != "" {
				if traceback != "" {
					traceback += ": "
				}
				traceback += result.Error.Evalue
			}
		}
		appendPart(traceback)
	}
	if backgroundOutput != nil {
		prefix := ""
		if text != "" {
			prefix = "\n"
		}
		text += prefix + "[background output (unattributed)]\n" + *backgroundOutput
	}
	return text
}

func IpythonToolSchema(defaultTimeoutSeconds int) json.RawMessage {
	codeDescription := "Python code to execute in the persistent Python REPL. Use the target project's own environment for project imports, tests, scripts, CLIs, and dependency checks instead of direct kernel imports."
	timeoutDescription := fmt.Sprintf("Seconds before this cell is interrupted (default %d unless the user configured otherwise, max %d).", defaultTimeoutSeconds, PythonReplTimeoutMaxSeconds)
	b, _ := json.Marshal(map[string]any{"type": "object", "required": []string{"code"}, "properties": map[string]any{"code": map[string]any{"type": "string", "description": codeDescription}, "timeout": map[string]any{"type": "integer", "description": timeoutDescription}}})
	return b
}

// KernelExecutor runs a Python cell on the session's persistent kernel.
type KernelExecutor interface {
	Execute(code string, options ExecuteOptions) (ExecuteResult, error)
}

// LateSentAgentMessageHandler delivers messages that arrive after their tool call has returned.
type LateSentAgentMessageHandler func(toolCallID string, message KernelSentAgentMessage)

// IpythonKernelRuntime ensures a session kernel is ready and kills it when an interrupted cell
// cannot be stopped. Implementations should reuse one live kernel for each session.
type IpythonKernelRuntime interface {
	Ensure(progress KernelBootstrapProgressHandler, signal *AbortSignal) (KernelExecutor, error)
	Kill()
}

// IpythonToolOptions supplies the session runtime and late-message delivery hook to python_repl.
type IpythonToolOptions struct {
	ToolCallID             string
	Provisioner            IpythonKernelRuntime
	OnLateSentAgentMessage LateSentAgentMessageHandler
}

type ipythonKernelRuntimeAdapter struct {
	provisioner *IpythonKernelProvisioner
}

func (runtime ipythonKernelRuntimeAdapter) Ensure(progress KernelBootstrapProgressHandler, signal *AbortSignal) (KernelExecutor, error) {
	kernel, err := runtime.provisioner.Ensure(progress, signal)
	if err != nil {
		return nil, err
	}
	return sessionCellLimit{kernel: kernel, defaultMS: runtime.provisioner.CellTimeoutMS()}, nil
}

// sessionCellLimit applies the session's cell time limit. The session decides whether cells are
// limited at all (nil or 0 never arms); the model's per-call `timeout` only replaces the default.
type sessionCellLimit struct {
	kernel    KernelExecutor
	defaultMS *uint64
}

func (limit sessionCellLimit) Execute(code string, options ExecuteOptions) (ExecuteResult, error) {
	if limit.defaultMS == nil || *limit.defaultMS == 0 {
		options.CellTimeoutMS = nil
	} else if options.CellTimeoutMS == nil {
		options.CellTimeoutMS = limit.defaultMS
	}
	return limit.kernel.Execute(code, options)
}

func (runtime ipythonKernelRuntimeAdapter) Kill() {
	runtime.provisioner.Kill()
}

// NewIpythonToolOptions adapts the session kernel provisioner to the python_repl tool contract.
func NewIpythonToolOptions(provisioner *IpythonKernelProvisioner, onLateSentAgentMessage LateSentAgentMessageHandler) IpythonToolOptions {
	return IpythonToolOptions{
		Provisioner:            ipythonKernelRuntimeAdapter{provisioner: provisioner},
		OnLateSentAgentMessage: onLateSentAgentMessage,
	}
}

// KernelRestartNotice explains that variables and resources were lost when the Python kernel restarted.
func KernelRestartNotice() string {
	return "<ipython_kernel_reset>\nThe Python kernel was restarted after a previous interrupted cell kept running. Variables, imports, async tasks, and open resources from before the restart are no longer available; recreate them before using them.\n</ipython_kernel_reset>"
}

func executeIpythonCell(provisioner IpythonKernelRuntime, reportProgress KernelBootstrapProgressHandler, code string, options ExecuteOptions) (ExecuteResult, bool, error) {
	kernel, err := provisioner.Ensure(reportProgress, options.Signal)
	if err != nil {
		return ExecuteResult{}, false, err
	}
	result, err := kernel.Execute(code, options)
	if err != nil {
		return ExecuteResult{}, false, err
	}
	restarted := result.TimedOutAfterMS != nil && result.Status == ExecuteStatusAborted
	if restarted {
		provisioner.Kill()
	}
	return result, restarted, nil
}

func marshalToolDetails(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

func sentAgentMessageJSON(message KernelSentAgentMessage) map[string]any {
	target := map[string]any{
		"activeSessionId": message.Target.ActiveSessionID,
		"sessionId":       message.Target.SessionID,
	}
	if message.Target.SessionName != nil {
		target["sessionName"] = *message.Target.SessionName
	}
	value := map[string]any{
		"id":             message.ID,
		"message":        message.Message,
		"deliveryStatus": string(message.DeliveryStatus),
		"target":         target,
	}
	if message.ReceiverRole != nil {
		value["receiverRole"] = string(*message.ReceiverRole)
	}
	return value
}

// ExecuteIpython runs one cell, formats its model result, and kills an unresponsive timed-out kernel.
func ExecuteIpython(options *IpythonToolOptions, code string, timeoutMS *uint64, signal *AbortSignal, onUpdate func(ToolUpdate), onLateSentAgentMessage LateSentAgentMessageCallback) (ToolExecutionResult, error) {
	reportProgress := func(message string) {
		if onUpdate != nil {
			onUpdate(ToolUpdate{
				Content: []ToolContentBlock{TextBlock(message)},
				Details: marshalToolDetails(map[string]string{"status": "starting"}),
			})
		}
	}
	stream := func(chunk string, _ StreamName) {
		if onUpdate != nil {
			onUpdate(ToolUpdate{
				Content: []ToolContentBlock{TextBlock(chunk)},
				Details: marshalToolDetails(map[string]string{"status": "ok"}),
			})
		}
	}
	result, restarted, err := executeIpythonCell(options.Provisioner, reportProgress, code, ExecuteOptions{
		ToolCallID:             options.ToolCallID,
		Signal:                 signal,
		CellTimeoutMS:          timeoutMS,
		OnStream:               stream,
		OnLateSentAgentMessage: onLateSentAgentMessage,
	})
	if err != nil {
		return ToolExecutionResult{}, err
	}
	text := FormatExecuteText(result, result.BackgroundOutput, restarted)
	if restarted {
		if text == "" {
			text = KernelRestartNotice()
		} else {
			text = KernelRestartNotice() + "\n\n" + text
		}
	}
	if result.EndedTurn && result.Status == ExecuteStatusOK {
		if text != "" {
			text += "\n"
		}
		text += "turn ended"
	}
	content := []ToolContentBlock{TextBlock(text)}
	content = append(content, ImageBlocksFromAttachments(result.Attachments)...)
	content = append(content, VideoBlocksFromAttachments(result.Attachments)...)

	status := "ok"
	switch result.Status {
	case ExecuteStatusOK:
	case ExecuteStatusAborted:
		if result.TimedOutAfterMS == nil {
			status = "aborted"
		} else {
			status = "error"
		}
	case ExecuteStatusError:
		status = "error"
	}
	details := map[string]any{"status": status, "kernelRestarted": restarted}
	if result.DurationMS != nil {
		details["durationMs"] = *result.DurationMS
	}
	if result.Stdout != "" {
		details["stdout"] = result.Stdout
	}
	if result.Stderr != "" {
		details["stderr"] = result.Stderr
	}
	if result.Result != nil {
		details["result"] = *result.Result
	}
	if result.BashCommands != nil {
		details["bashCommands"] = result.BashCommands
	}
	if len(result.TranscriptReads) > 0 {
		details["transcriptReads"] = result.TranscriptReads
	}
	if result.BackgroundOutput != nil {
		details["backgroundOutput"] = *result.BackgroundOutput
	}
	if result.Error != nil {
		details["error"] = result.Error
		details["errorEname"] = result.Error.Ename
	}
	if len(result.Diffs) > 0 {
		diffs := make([]map[string]string, 0, len(result.Diffs))
		for _, diff := range result.Diffs {
			startLine := 1
			if diff.StartLine != nil && *diff.StartLine <= uint64(^uint(0)>>1) {
				startLine = int(*diff.StartLine)
			}
			diffs = append(diffs, map[string]string{
				"path": diff.Path,
				"diff": generateDiffString(diff.OldStr, diff.NewStr, 4, startLine),
			})
		}
		details["diffs"] = diffs
	}
	if len(result.SentAgentMessages) > 0 {
		messages := make([]map[string]any, 0, len(result.SentAgentMessages))
		for _, message := range result.SentAgentMessages {
			messages = append(messages, sentAgentMessageJSON(message))
		}
		details["sentAgentMessages"] = messages
	}
	if len(result.ReleaseToolOutputs) > 0 {
		details["releaseToolOutputs"] = result.ReleaseToolOutputs
	}
	if result.ContextNote != nil {
		details["contextNote"] = *result.ContextNote
	}
	encodedDetails, err := json.Marshal(details)
	if err != nil {
		return ToolExecutionResult{}, err
	}
	var terminate *bool
	if result.EndedTurn && result.Status == ExecuteStatusOK {
		ended := true
		terminate = &ended
	}
	return ToolExecutionResult{
		Content:   content,
		Details:   encodedDetails,
		IsError:   result.Status == ExecuteStatusError || result.Status == ExecuteStatusAborted,
		Terminate: terminate,
	}, nil
}

// CreateIpythonToolDefinition returns the sequential python_repl model tool.
func CreateIpythonToolDefinition(_ string, options IpythonToolOptions) ToolDefinition {
	mode := ExecutionModeSequential
	return ToolDefinition{
		Name:          types.PythonToolName,
		Label:         types.PythonToolName,
		Description:   IpythonToolDescription,
		PromptSnippet: "python_repl - persistent Python REPL for code, state, and bash() orchestration",
		Parameters:    IpythonToolSchema(60),
		ExecutionMode: &mode,
		Execute: func(toolCallID string, params any, signal *AbortSignal, onUpdate func(ToolUpdate)) (ToolExecutionResult, error) {
			values, ok := params.(map[string]any)
			if !ok {
				encoded, err := json.Marshal(params)
				if err != nil {
					return ToolExecutionResult{}, err
				}
				if err := json.Unmarshal(encoded, &values); err != nil {
					return ToolExecutionResult{}, err
				}
			}
			code, ok := values["code"].(string)
			if !ok {
				return ToolExecutionResult{}, fmt.Errorf("python_repl tool requires a code string")
			}
			var lateMessageCallback LateSentAgentMessageCallback
			if handler := options.OnLateSentAgentMessage; handler != nil {
				lateMessageCallback = func(message KernelSentAgentMessage) {
					handler(toolCallID, message)
				}
			}
			invocationOptions := options
			invocationOptions.ToolCallID = toolCallID
			return ExecuteIpython(&invocationOptions, code, TimeoutArgMS(values), signal, onUpdate, lateMessageCallback)
		},
	}
}
