package core

import (
	"encoding/json"
	"sync"
	"time"
)

const DefaultMaxOutputChars = 65536
const HostRequestShutdownTimeoutMS uint64 = 5000
const KernelShutdownTimeoutMS uint64 = 5000
const DefaultSnapshotDebounceMS uint64 = 1500
const SnapshotExecutionTimeoutMS uint64 = 5000
const RestoreExecutionTimeoutMS uint64 = 30000
const BootstrapExecutionTimeoutMS uint64 = 30000
const KernelAbortGraceMS uint64 = 1000
const KernelBusyReuseWaitMS uint64 = 5000
const KernelBusyInterruptIntervalMS uint64 = 500
const MaxLateSentAgentMessageHandlers = 256
const KernelBusyAfterInterruptMessage = "The Python kernel is still running the previously interrupted cell. Wait and try again, or kill the kernel to start fresh."
const MaxBackgroundOutputChars = 64 * 1024
const MaxKernelStderrChars = 8 * 1024

var FactoryActivityActions = [...]string{"graph", "status", "watch", "run", "stop", "resume"}

const FactoryWatchTimeoutMSCap uint64 = 60000
const FactorySettleTimeoutMS uint64 = 5000
const MaxKernelStderrLogBytes uint64 = 5 * 1024 * 1024
const KernelStderrLogBudgetMarker = "[stderr log budget exhausted]\n"
const MaxAttachmentDataChars = 10000000
const DiffDisplayMIME = "application/vnd.beehive.diff+json"
const AttachmentDisplayMIME = "application/vnd.beehive.attachment+json"
const AgentMessageDisplayMIME = "application/vnd.beehive.agent-message+json"
const BashActivityDisplayMIME = "application/vnd.beehive.bash-activity+json"
const BashCommandDisplayMIME = "application/vnd.beehive.bash-command+json"
const TranscriptReadDisplayMIME = "application/vnd.beehive.transcript-read+json"
const BashCompletedRequestType = "bash.completed"
const EndTurnRequestType = "rlm.end_turn"

type StreamName uint8

const (
	StreamStdout StreamName = iota
	StreamStderr
)

type StreamCallback func(string, StreamName)
type BackgroundWorkSettledCallback func()

type KernelShutdownOptions struct {
	Snapshot          bool
	DrainHostRequests bool
}

type KernelDiffDisplay struct {
	Path      string  `json:"path"`
	OldStr    string  `json:"old_str"`
	NewStr    string  `json:"new_str"`
	StartLine *uint64 `json:"start_line,omitempty"`
}
type KernelSentAgentMessage struct {
	ID             string                 `json:"id"`
	Message        string                 `json:"message"`
	DeliveryStatus SentDeliveryStatus     `json:"deliveryStatus"`
	ReceiverRole   *ReceiverRole          `json:"receiverRole,omitempty"`
	Target         SentAgentMessageTarget `json:"target"`
}
type SentDeliveryStatus string

const (
	SentDelivered SentDeliveryStatus = "delivered"
	SentQueued    SentDeliveryStatus = "queued"
)

type ReceiverRole string

const (
	ReceiverParent  ReceiverRole = "parent"
	ReceiverSibling ReceiverRole = "sibling"
	ReceiverChild   ReceiverRole = "child"
)

type SentAgentMessageTarget struct {
	ActiveSessionID string  `json:"activeSessionId"`
	SessionID       string  `json:"sessionId"`
	SessionName     *string `json:"sessionName,omitempty"`
}
type KernelBashCommands struct {
	First string `json:"first"`
	Count int    `json:"count"`
	Lines int    `json:"lines"`
}
type KernelError = KernelErrorInfo
type LateSentAgentMessageCallback func(KernelSentAgentMessage)
type ExecuteOptions struct {
	Signal                 *AbortSignal
	OnStream               StreamCallback
	OnLateSentAgentMessage LateSentAgentMessageCallback
	MaxOutputChars         *int
	Internal               bool
	ProtocolRepair         bool
	CellTimeoutMS          *uint64
}
type HostRequestPayload struct {
	Data json.RawMessage `json:"data"`
}
type HostRequestHandler func(HostRequestPayload) (json.RawMessage, error)
type hostHandlerState struct {
	mu       sync.RWMutex
	handlers map[string]HostRequestHandler
}
type HostRequestHandlers struct{ state *hostHandlerState }

var hostHandlerInitMu sync.Mutex

func (h *HostRequestHandlers) ensureState() *hostHandlerState {
	if h.state != nil {
		return h.state
	}
	hostHandlerInitMu.Lock()
	defer hostHandlerInitMu.Unlock()
	if h.state == nil {
		h.state = &hostHandlerState{handlers: map[string]HostRequestHandler{}}
	}
	return h.state
}
func (h HostRequestHandlers) Clone() HostRequestHandlers { return h }
func (h *HostRequestHandlers) Register(name string, handler HostRequestHandler) {
	old := h.ensureState()
	old.mu.RLock()
	next := make(map[string]HostRequestHandler, len(old.handlers)+1)
	for k, v := range old.handlers {
		next[k] = v
	}
	old.mu.RUnlock()
	next[name] = handler
	h.state = &hostHandlerState{handlers: next}
}
func (h *HostRequestHandlers) Merge(other HostRequestHandlers) {
	current := h.ensureState()
	current.mu.RLock()
	next := make(map[string]HostRequestHandler, len(current.handlers))
	for k, v := range current.handlers {
		next[k] = v
	}
	current.mu.RUnlock()
	if other.state != nil {
		other.state.mu.RLock()
		for k, v := range other.state.handlers {
			next[k] = v
		}
		other.state.mu.RUnlock()
	}
	h.state = &hostHandlerState{handlers: next}
}
func (h HostRequestHandlers) Get(name string) (HostRequestHandler, bool) {
	if h.state == nil {
		return nil, false
	}
	h.state.mu.RLock()
	defer h.state.mu.RUnlock()
	v, ok := h.state.handlers[name]
	return v, ok
}
func (h HostRequestHandlers) IsEmpty() bool { return h.Len() == 0 }
func (h HostRequestHandlers) Len() int {
	if h.state == nil {
		return 0
	}
	h.state.mu.RLock()
	defer h.state.mu.RUnlock()
	return len(h.state.handlers)
}

type KernelSnapshotConfig struct {
	Path             string
	ManifestPath     string
	MaxBytes         *uint64
	MaxVariableBytes *uint64
	DebounceMS       *uint64
}
type KernelManagerOptions struct {
	Python                  *string
	Cwd                     *string
	Env                     map[string]string
	SessionID               *string
	HostHandlers            HostRequestHandlers
	PythonSkills            []KernelPythonSkill
	OnBackgroundWorkSettled BackgroundWorkSettledCallback
	Snapshot                *KernelSnapshotConfig
	BootstrapCode           *string
	StderrLogPath           *string
}
type AttachmentOversized struct{}

func rawObject(raw json.RawMessage) map[string]json.RawMessage {
	var o map[string]json.RawMessage
	_ = json.Unmarshal(raw, &o)
	return o
}
func kernelRawString(o map[string]json.RawMessage, key string) (string, bool) {
	var v *string
	if err := json.Unmarshal(o[key], &v); err != nil || v == nil {
		return "", false
	}
	return *v, true
}
func ParseDiffDisplay(payload json.RawMessage) (*KernelDiffDisplay, bool) {
	o := rawObject(payload)
	path, ok := kernelRawString(o, "path")
	if !ok {
		return nil, false
	}
	old, ok := kernelRawString(o, "old_str")
	if !ok {
		return nil, false
	}
	newValue, ok := kernelRawString(o, "new_str")
	if !ok {
		return nil, false
	}
	d := &KernelDiffDisplay{Path: path, OldStr: old, NewStr: newValue}
	if raw, ok := o["start_line"]; ok {
		var n uint64
		if json.Unmarshal(raw, &n) == nil {
			d.StartLine = &n
		}
	}
	return d, true
}
func ParseAttachmentDisplay(payload json.RawMessage) (*KernelAttachment, *AttachmentOversized) {
	o := rawObject(payload)
	mime, ok := kernelRawString(o, "mime_type")
	if !ok {
		return nil, nil
	}
	data, ok := kernelRawString(o, "data")
	if !ok {
		return nil, nil
	}
	if len(data) > MaxAttachmentDataChars {
		return nil, &AttachmentOversized{}
	}
	a := &KernelAttachment{MimeType: mime, Data: data}
	if path, ok := kernelRawString(o, "path"); ok {
		a.Path = &path
	}
	return a, nil
}
func ParseSentAgentMessage(payload json.RawMessage) (*KernelSentAgentMessage, bool) {
	o := rawObject(payload)
	target := rawObject(o["target"])
	id, ok := kernelRawString(o, "id")
	if !ok {
		return nil, false
	}
	message, ok := kernelRawString(o, "message")
	if !ok {
		return nil, false
	}
	status, ok := kernelRawString(o, "deliveryStatus")
	if !ok {
		return nil, false
	}
	delivery := SentDeliveryStatus(status)
	if delivery != SentDelivered && delivery != SentQueued {
		return nil, false
	}
	activeID, ok := kernelRawString(target, "activeSessionId")
	if !ok {
		return nil, false
	}
	sessionID, ok := kernelRawString(target, "sessionId")
	if !ok {
		return nil, false
	}
	result := &KernelSentAgentMessage{ID: id, Message: message, DeliveryStatus: delivery, Target: SentAgentMessageTarget{ActiveSessionID: activeID, SessionID: sessionID}}
	if role, ok := kernelRawString(o, "receiverRole"); ok {
		r := ReceiverRole(role)
		if r == ReceiverParent || r == ReceiverSibling || r == ReceiverChild {
			result.ReceiverRole = &r
		}
	}
	if name, ok := kernelRawString(target, "sessionName"); ok {
		result.Target.SessionName = &name
	}
	return result, true
}

var FACTORY_ACTIVITY_ACTIONS = [...]string{"graph", "status", "watch", "run", "stop", "resume"}

const FACTIVITY_WATCH_TIMEOUT_MS_CAP uint64 = 60000
const FACTIVITY_SETTLE_TIMEOUT_MS uint64 = 5000
const MAX_KERNEL_STDERR_LOG_BYTES uint64 = 5 * 1024 * 1024
const KERNEL_STDERR_LOG_BUDGET_MARKER = KernelStderrLogBudgetMarker
const MAX_ATTACHMENT_DATA_CHARS = MaxAttachmentDataChars
const DEFAULT_MAX_OUTPUT_CHARS = DefaultMaxOutputChars
const HOST_REQUEST_SHUTDOWN_TIMEOUT_MS = HostRequestShutdownTimeoutMS
const KERNEL_SHUTDOWN_TIMEOUT_MS = KernelShutdownTimeoutMS
const DEFAULT_SNAPSHOT_DEBOUNCE_MS = DefaultSnapshotDebounceMS
const SNAPSHOT_EXECUTION_TIMEOUT_MS = SnapshotExecutionTimeoutMS
const RESTORE_EXECUTION_TIMEOUT_MS = RestoreExecutionTimeoutMS
const BOOTSTRAP_EXECUTION_TIMEOUT_MS = BootstrapExecutionTimeoutMS
const KERNEL_ABORT_GRACE_MS = KernelAbortGraceMS
const KERNEL_BUSY_REUSE_WAIT_MS = KernelBusyReuseWaitMS
const KERNEL_BUSY_INTERRUPT_INTERVAL_MS = KernelBusyInterruptIntervalMS
const MAX_LATE_SENT_AGENT_MESSAGE_HANDLERS = MaxLateSentAgentMessageHandlers
const KERNEL_BUSY_AFTER_INTERRUPT_MESSAGE = KernelBusyAfterInterruptMessage
const MAX_BACKGROUND_OUTPUT_CHARS = MaxBackgroundOutputChars
const MAX_KERNEL_STDERR_CHARS = MaxKernelStderrChars
const DIFF_DISPLAY_MIME = DiffDisplayMIME
const ATTACHMENT_DISPLAY_MIME = AttachmentDisplayMIME
const AGENT_MESSAGE_DISPLAY_MIME = AgentMessageDisplayMIME
const BASH_ACTIVITY_DISPLAY_MIME = BashActivityDisplayMIME
const BASH_COMMAND_DISPLAY_MIME = BashCommandDisplayMIME
const TRANSCRIPT_READ_DISPLAY_MIME = TranscriptReadDisplayMIME
const BASH_COMPLETED_REQUEST_TYPE = BashCompletedRequestType
const END_TURN_REQUEST_TYPE = EndTurnRequestType

func parseDiffDisplay(payload json.RawMessage) (*KernelDiffDisplay, bool) {
	return ParseDiffDisplay(payload)
}
func parseAttachmentDisplay(payload json.RawMessage) (*KernelAttachment, *AttachmentOversized) {
	return ParseAttachmentDisplay(payload)
}
func parseSentAgentMessage(payload json.RawMessage) (*KernelSentAgentMessage, bool) {
	return ParseSentAgentMessage(payload)
}

type InternalExecuteResult struct {
	result     ExecuteResult
	doneFields json.RawMessage
}

func abortedExecuteResult(started time.Time) InternalExecuteResult {
	ms := uint64(time.Since(started).Milliseconds())
	return InternalExecuteResult{result: ExecuteResult{Stdout: "", Stderr: "", Status: ExecuteStatusAborted, DurationMS: &ms}}
}
func (r InternalExecuteResult) ResultValue() ExecuteResult { return r.result }
func (r InternalExecuteResult) DoneFields() json.RawMessage {
	return append(json.RawMessage(nil), r.doneFields...)
}

const MAX_HANDLED_HOST_REQUEST_IDS = 256

type ManifestStat struct {
	mtime time.Time
	size  uint64
}
type CaptureFreshness struct {
	userExecutions uint64
	epoch          uint64
	payloadStat    *ManifestStat
	manifestStat   *ManifestStat
	result         SnapshotResult
	liveOverCap    bool
}
type RestoredNamespaceSkip struct {
	manifestStat        *ManifestStat
	completedExecutions uint64
}

const DEFAULT_SNAPSHOT_MAX_BYTES uint64 = 256 * 1024 * 1024
const DEFAULT_SNAPSHOT_MAX_VARIABLE_BYTES uint64 = 16 * 1024 * 1024
const REPAIR_STEP_TIMEOUT_MS uint64 = 30000
