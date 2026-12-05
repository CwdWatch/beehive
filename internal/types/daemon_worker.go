package types

import "encoding/json"

type DaemonWorkerLifecycle string
type DaemonWorkerRosterOutbound struct {
	Type            string                     `json:"type"`
	Entries         json.RawMessage            `json:"entries,omitempty"`
	RemovedAgentIDs []string                   `json:"removedAgentIds,omitempty"`
	Snapshot        *bool                      `json:"snapshot,omitempty"`
	Rest            map[string]json.RawMessage `json:"-"`
	Raw             json.RawMessage            `json:"-"`
}
type DaemonWorkerFrameHeader struct {
	Kind             string                     `json:"kind"`
	RequestID        *string                    `json:"requestId,omitempty"`
	CommandType      *string                    `json:"commandType,omitempty"`
	OutboundType     *string                    `json:"outboundType,omitempty"`
	ActiveSessionID  *string                    `json:"activeSessionId,omitempty"`
	SnapshotID       *string                    `json:"snapshotId,omitempty"`
	SessionEventType *string                    `json:"sessionEventType,omitempty"`
	PayloadEncoding  *PayloadEncoding           `json:"payloadEncoding,omitempty"`
	SnapshotPurpose  *SnapshotPurpose           `json:"snapshotPurpose,omitempty"`
	Rest             map[string]json.RawMessage `json:"-"`
	Raw              json.RawMessage            `json:"-"`
}
type PayloadEncoding string
type DaemonWorkerPeerGrant struct {
	GrantID          string `json:"grantId"`
	Token            string `json:"token"`
	ExpiresAt        string `json:"expiresAt"`
	Purpose          string `json:"purpose"`
	WorkerInstanceID string `json:"workerInstanceId"`
	ActiveSessionID  string `json:"activeSessionId"`
	IssuerGeneration string `json:"issuerGeneration"`
}
type DaemonPeerCommand struct {
	Type             string          `json:"-"`
	ID               *string         `json:"-"`
	GrantID          string          `json:"-"`
	Token            string          `json:"-"`
	WorkerInstanceID string          `json:"-"`
	Purpose          string          `json:"-"`
	Raw              json.RawMessage `json:"-"`
}
type DaemonWorkerCommand struct {
	Type string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}
type DurableDaemonCreateCommand struct {
	SessionPath *string                    `json:"sessionPath,omitempty"`
	NoSession   *bool                      `json:"noSession,omitempty"`
	Rest        map[string]json.RawMessage `json:"-"`
}
type DaemonWorkerDescriptor struct {
	Version                  uint32                     `json:"version"`
	WorkerID                 string                     `json:"workerId"`
	PID                      uint64                     `json:"pid"`
	ProcessStartID           *string                    `json:"processStartId,omitempty"`
	SocketPath               string                     `json:"socketPath"`
	RecoveryJournalPath      string                     `json:"recoveryJournalPath"`
	OrphanProcessJournalPath *string                    `json:"orphanProcessJournalPath,omitempty"`
	SupervisorSocketPath     string                     `json:"supervisorSocketPath"`
	AuthenticationToken      string                     `json:"authenticationToken"`
	WorkerInstanceID         *string                    `json:"workerInstanceId,omitempty"`
	RootActiveSessionID      string                     `json:"rootActiveSessionId"`
	OwnerClientID            *string                    `json:"ownerClientId,omitempty"`
	RootSessionID            *string                    `json:"rootSessionId,omitempty"`
	SessionFile              *string                    `json:"sessionFile,omitempty"`
	SessionDir               *string                    `json:"sessionDir,omitempty"`
	TelemetryDisabled        *bool                      `json:"telemetryDisabled,omitempty"`
	CreatedAt                string                     `json:"createdAt"`
	UpdatedAt                string                     `json:"updatedAt"`
	Lifecycle                DaemonWorkerLifecycle      `json:"lifecycle"`
	CreateCommand            DurableDaemonCreateCommand `json:"createCommand"`
	ConsecutiveFailures      uint64                     `json:"consecutiveFailures"`
	StopRequestedAt          *string                    `json:"stopRequestedAt,omitempty"`
	ArchiveOnStop            *bool                      `json:"archiveOnStop,omitempty"`
	LastFailureAt            *string                    `json:"lastFailureAt,omitempty"`
	LastError                *string                    `json:"lastError,omitempty"`
	Rest                     map[string]json.RawMessage `json:"-"`
}

const (
	DaemonWorkerLifecycleStarting   DaemonWorkerLifecycle = "starting"
	DaemonWorkerLifecycleReady      DaemonWorkerLifecycle = "ready"
	DaemonWorkerLifecycleRecovering DaemonWorkerLifecycle = "recovering"
	DaemonWorkerLifecycleFailed     DaemonWorkerLifecycle = "failed"
	PayloadEncodingJsonl            PayloadEncoding       = "jsonl"
	PayloadEncodingAssistantDelta   PayloadEncoding       = "assistant-delta"
)
