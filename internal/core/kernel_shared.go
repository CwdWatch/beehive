package core

import (
	"encoding/json"
	"sync"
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
type StreamCallback func(string, StreamName)
type BackgroundWorkSettledCallback func()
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
type HostRequestHandlers struct {
	mu       *sync.RWMutex
	handlers map[string]HostRequestHandler
}

func (h *HostRequestHandlers) Register(requestType string, handler HostRequestHandler) {
	if h.mu == nil {
		h.mu = &sync.RWMutex{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.handlers == nil {
		h.handlers = map[string]HostRequestHandler{}
	}
	h.handlers[requestType] = handler
}
func (h *HostRequestHandlers) Merge(other HostRequestHandlers) {
	if h.mu == nil {
		h.mu = &sync.RWMutex{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.handlers == nil {
		h.handlers = map[string]HostRequestHandler{}
	}
	if other.mu == nil {
		for k, v := range other.handlers {
			h.handlers[k] = v
		}
		return
	}
	other.mu.RLock()
	defer other.mu.RUnlock()
	for k, v := range other.handlers {
		h.handlers[k] = v
	}
}
func (h *HostRequestHandlers) Get(name string) (HostRequestHandler, bool) {
	if h.mu == nil {
		return h.handlers[name], h.handlers[name] != nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	v, ok := h.handlers[name]
	return v, ok
}
func (h *HostRequestHandlers) IsEmpty() bool { return h.Len() == 0 }
func (h *HostRequestHandlers) Len() int {
	if h.mu == nil {
		return len(h.handlers)
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.handlers)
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
