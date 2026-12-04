package daemon

import (
	"bytes"
	"encoding/json"
)

// ClientLines is a sequence of client wire frames and a close-after-write flag.
type ClientLines struct {
	Frames []json.RawMessage
	Close  bool
}

// ClientCommandEnvelope carries the JSON command and identifiers echoed by its reply.
type ClientCommandEnvelope struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Command json.RawMessage `json:"command"`
}

// ClientCommandType resolves the command type from a bare command or envelope.
func ClientCommandType(command json.RawMessage) string {
	var v map[string]json.RawMessage
	if json.Unmarshal(command, &v) != nil {
		return ""
	}
	if nested, ok := v["command"]; ok {
		command = nested
		v = nil
		_ = json.Unmarshal(command, &v)
	}
	var kind string
	_ = json.Unmarshal(v["type"], &kind)
	return kind
}

// ClientActiveSessionSelector extracts the session selector from a bare command or
// command envelope. The boolean preserves Rust Option semantics: null/absent is false,
// while an explicitly empty string is present and will fail route resolution.
func ClientActiveSessionSelector(command json.RawMessage) (string, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(command, &fields) != nil {
		return "", false
	}
	if nested, ok := fields["command"]; ok {
		if json.Unmarshal(nested, &fields) != nil {
			return "", false
		}
	}
	raw, ok := fields["activeSessionId"]
	if !ok || string(raw) == "null" {
		return "", false
	}
	var selector string
	if json.Unmarshal(raw, &selector) != nil {
		return "", false
	}
	return selector, true
}

// ClientResponseSpliceable reports whether a worker response can be relayed as raw
// bytes without supervisor-side parsing or bookkeeping.
func ClientResponseSpliceable(command, reply json.RawMessage, rebound bool) bool {
	kind := ClientCommandType(command)
	attachFamily := kind == "attach" || kind == "reattach"
	var commandFields map[string]json.RawMessage
	if json.Unmarshal(command, &commandFields) == nil {
		if nested, ok := commandFields["command"]; ok {
			_ = json.Unmarshal(nested, &commandFields)
		}
	}
	clientWantsChunked := false
	if attachFamily {
		var capabilities []string
		if json.Unmarshal(commandFields["capabilities"], &capabilities) == nil {
			for _, capability := range normalizeClientCapabilities(capabilities) {
				if capability == "chunked_snapshot" {
					clientWantsChunked = true
					break
				}
			}
		}
	}
	typedNeeded := rebound || clientWantsChunked
	switch kind {
	case "detach", "kill", "rename", "set_session_name":
		typedNeeded = true
	case "cron_add", "heartbeat_set":
		var promote bool
		_ = json.Unmarshal(commandFields["promoteOwnedSession"], &promote)
		typedNeeded = typedNeeded || promote
	}
	if typedNeeded || !bytes.HasPrefix(reply, []byte(`{"type":"response"`)) {
		return false
	}
	if !attachFamily {
		return true
	}
	var hints struct {
		Success         *bool   `json:"success"`
		ActiveSessionID *string `json:"activeSessionId"`
	}
	return json.Unmarshal(reply, &hints) == nil && hints.Success != nil && hints.ActiveSessionID != nil
}

// ClientRouteResolution is the routing decision before a command is sent to a worker.
type ClientRouteResolution struct {
	Worker    *ResidentWorker
	ReboundTo string
	Handled   bool
	Error     string
}

// ResolveClientRouteTarget applies direct lookup, stale-binding rebind, and passive-session
// wake routing. A detach to a superseded id is consumed locally so it cannot drop the fresh
// attachment by reaching the worker.
func (s *Supervisor) ResolveClientRouteTarget(ctx context.Context, command json.RawMessage, selector string, attached *ClientSubscriptions) ClientRouteResolution {
	if worker, err := s.registry.Resolve(selector); err == nil {
		return ClientRouteResolution{Worker: worker}
	}
	kind := ClientCommandType(command)
	if worker := s.BindingTarget(selector); worker != nil {
		if kind == "detach" {
			attached.Detach(s.subscribers, selector)
			return ClientRouteResolution{Handled: true}
		}
		return ClientRouteResolution{Worker: worker, ReboundTo: s.RebindConnection(selector, worker, attached)}
	}
	if kind == "prompt" || kind == "prompt_and_wait" || kind == "steer" ||
		kind == "follow_up" || kind == "attach" || kind == "reattach" ||
		kind == "rename" || kind == "wait_for_idle" {
		wake := s.WakeSavedSession(ctx, selector)
		if wake.Woken == nil {
			return ClientRouteResolution{Error: wake.Fallthrough}
		}
		return ClientRouteResolution{Worker: wake.Woken, ReboundTo: s.RebindConnection(selector, wake.Woken, attached)}
	}
	return ClientRouteResolution{Error: unknownActiveSession(selector)}
}
