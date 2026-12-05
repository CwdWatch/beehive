package types

import "encoding/json"

type DaemonWorkerLifecycle string
type DaemonWorkerRosterOutbound struct {
	Type string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}
type DaemonWorkerFrameHeader struct {
	Kind string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}
type PayloadEncoding string
type DaemonWorkerPeerGrant struct{ Raw json.RawMessage }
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
type DurableDaemonCreateCommand struct{ Raw json.RawMessage }
type DaemonWorkerDescriptor struct{ Raw json.RawMessage }

const (
	DaemonWorkerLifecycleStarting   DaemonWorkerLifecycle = "starting"
	DaemonWorkerLifecycleReady      DaemonWorkerLifecycle = "ready"
	DaemonWorkerLifecycleRecovering DaemonWorkerLifecycle = "recovering"
	DaemonWorkerLifecycleFailed     DaemonWorkerLifecycle = "failed"
	PayloadEncodingJsonl            PayloadEncoding       = "jsonl"
	PayloadEncodingAssistantDelta   PayloadEncoding       = "assistant-delta"
)
