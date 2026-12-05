package types

var daemonWorkerCommandFieldKinds = map[string][]daemonCommandFieldSchema{
	"worker_auth":                    {{"id", "?string"}, {"token", "string"}, {"workerInstanceId", "?string"}, {"supervisorGeneration", "string"}, {"supervisorPid", "uint64"}, {"supervisorProcessStartId", "?string"}, {"supervisorSocketPath", "string"}},
	"worker_subscribe":               {{"id", "?string"}, {"activeSessionId", "string"}, {"capabilities", "?[]string"}},
	"worker_unsubscribe":             {{"id", "?string"}, {"activeSessionId", "string"}},
	"worker_register_peer_transport": {{"id", "?string"}, {"grant", "object:DaemonWorkerPeerGrant"}},
	"worker_archive_and_shutdown":    {{"id", "?string"}},
	"worker_passivate_idle_children": {{"id", "?string"}, {"idleEvictionMinutes", "any"}, {"now", "uint64"}, {"limit", "uint64"}},
	"worker_deliver_message":         {{"id", "?string"}, {"targetActiveSessionId", "string"}, {"message", "string"}, {"sender", "any"}, {"deliveryMode", "?any"}, {"priority", "?string"}},
	"worker_prepare_update":          {{"id", "?string"}},
	"worker_commit_update":           {{"id", "?string"}},
	"worker_cancel_update":           {{"id", "?string"}},
}

var daemonWorkerRosterFieldKinds = map[string][]daemonCommandFieldSchema{
	"roster_delta":     {{"entries", "any"}, {"removedAgentIds", "?[]string"}, {"snapshot", "?bool"}},
	"roster_heartbeat": nil,
}

var daemonPeerCommandFieldKinds = map[string][]daemonCommandFieldSchema{
	"peer_auth": {{"id", "?string"}, {"grantId", "string"}, {"token", "string"}, {"workerInstanceId", "string"}, {"purpose", "string"}},
}
