package types

// daemonOutboundFieldKinds mirrors the serde field types for each outbound variant.
var daemonOutboundFieldKinds = map[string][]daemonCommandFieldSchema{
	"response": {
		{"id", "?string"},
		{"command", "string"},
		{"success", "bool"},
		{"data", "?any"},
		{"error", "?string"},
		{"errorInfo", "?object:DaemonErrorInfo"},
	},
	"session_list_progress": {
		{"id", "?string"},
		{"command", "string"},
		{"activeSessionId", "?string"},
		{"loaded", "uint64"},
		{"total", "uint64"},
	},
	"session_list_item": {
		{"id", "?string"},
		{"command", "string"},
		{"activeSessionId", "?string"},
		{"session", "object:DaemonSavedSessionInfo"},
	},
	"daemon_hello": {
		{"socketPath", "string"},
		{"protocol", "object:DaemonProtocolInfo"},
		{"schemaId", "?string"},
		{"schemaRevision", "?uint64"},
		{"appVersion", "?string"},
		{"runtime", "?object:DaemonRuntimeIdentity"},
		{"supervisorGeneration", "?string"},
		{"supervisorPid", "?uint64"},
		{"supervisorOwnerToken", "?string"},
		{"supervisorProcessStartId", "?string"},
		{"supervisorSocketPath", "?string"},
		{"clientId", "string"},
		{"serverCapabilities", "[]string"},
	},
	"daemon_closing": {
		{"reason", "enum:DaemonClosingReason"},
	},
	"heartbeats_changed": {},
	"roster_update": {
		{"changed", "any"},
		{"removed", "?[]string"},
		{"resync", "?bool"},
	},
	"session_event": {
		{"activeSessionId", "string"},
		{"event", "any"},
		{"meta", "?object:DaemonEventMeta"},
	},
	"side_question_event": {
		{"activeSessionId", "string"},
		{"event", "any"},
	},
	"session_replaced": {
		{"activeSessionId", "string"},
		{"state", "any"},
		{"messages", "[]AgentMessage"},
		{"snapshotFollows", "?bool"},
		{"meta", "?object:DaemonEventMeta"},
	},
	"session_resynced": {
		{"activeSessionId", "string"},
		{"snapshot", "object:DaemonSessionSnapshot"},
		{"meta", "?object:DaemonEventMeta"},
	},
	"session_attached": {
		{"activeSessionId", "string"},
		{"state", "any"},
		{"messages", "[]AgentMessage"},
		{"snapshot", "?object:DaemonSessionSnapshot"},
		{"replay", "?object:DaemonReplayInfo"},
		{"lastEventSequence", "?uint64"},
	},
	"session_snapshot_begin": {
		{"activeSessionId", "string"},
		{"snapshotId", "string"},
		{"snapshot", "any"},
		{"messageCount", "uint64"},
		{"targetChunkBytes", "uint64"},
		{"purpose", "?enum:SnapshotPurpose"},
	},
	"session_snapshot_chunk": {
		{"activeSessionId", "string"},
		{"snapshotId", "string"},
		{"index", "uint64"},
		{"messages", "[]AgentMessage"},
	},
	"session_snapshot_end": {
		{"activeSessionId", "string"},
		{"snapshotId", "string"},
		{"chunkCount", "uint64"},
		{"lastEventSequence", "uint64"},
		{"lastEventCursor", "?object:DaemonEventCursor"},
	},
	"session_snapshot_failed": {
		{"activeSessionId", "string"},
		{"snapshotId", "string"},
		{"error", "string"},
	},
	"session_detached": {
		{"activeSessionId", "string"},
	},
	"session_binding": {
		{"previousActiveSessionId", "string"},
		{"activeSessionId", "string"},
		{"sessionId", "?string"},
		{"sessionFile", "?string"},
	},
	"session_closed": {
		{"activeSessionId", "string"},
		{"reason", "enum:DaemonSessionClosedReason"},
		{"meta", "?object:DaemonEventMeta"},
	},
}
