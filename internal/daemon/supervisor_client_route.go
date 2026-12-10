package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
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

// clientCommandFields returns the command object from a bare command or command envelope.
func clientCommandFields(command json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(command, &fields) != nil || fields == nil {
		return nil
	}
	var envelopeType string
	_ = json.Unmarshal(fields["type"], &envelopeType)
	if envelopeType != "" && envelopeType != "command" {
		return fields
	}
	var nested map[string]json.RawMessage
	if json.Unmarshal(fields["command"], &nested) == nil && nested != nil {
		return nested
	}
	if envelopeType == "command" {
		return nil
	}
	return fields
}

// ClientCommandType resolves the command type from a bare command or envelope.
func ClientCommandType(command json.RawMessage) string {
	fields := clientCommandFields(command)
	var kind string
	_ = json.Unmarshal(fields["type"], &kind)
	return kind
}

// ClientActiveSessionSelector extracts the session selector from a bare command or
// command envelope. The boolean is false for null or absent selectors,
// while an explicitly empty string is present and will fail route resolution.
func ClientActiveSessionSelector(command json.RawMessage) (string, bool) {
	fields := clientCommandFields(command)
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
	commandFields := clientCommandFields(command)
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
	Frames    [][]byte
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
	if s.sessionBindings != nil {
		if binding := s.sessionBindings.bindingFor(selector); binding != nil {
			wake := s.wakeBoundSession(ctx, binding)
			if wake.Kind != WakeOutcomeWoken {
				return ClientRouteResolution{Error: wake.Message}
			}
			return ClientRouteResolution{Worker: wake.Resident, ReboundTo: s.RebindConnection(selector, wake.Resident, attached)}
		}
	}
	if kind == "prompt" || kind == "prompt_and_wait" || kind == "steer" ||
		kind == "follow_up" || kind == "attach" || kind == "reattach" ||
		kind == "rename" || kind == "wait_for_idle" || kind == "resume_queue" ||
		kind == "get_session_context" || kind == "set_session_context" {
		wake := s.WakeSavedSession(ctx, selector)
		if wake.Woken == nil {
			return ClientRouteResolution{Error: wake.Fallthrough}
		}
		return ClientRouteResolution{Worker: wake.Woken, ReboundTo: s.RebindConnection(selector, wake.Woken, attached)}
	}
	if kind == "get_session_messages" {
		var input struct {
			Start       int64    `json:"start"`
			Limit       uint64   `json:"limit"`
			Roles       []string `json:"roles"`
			SessionFile *string  `json:"sessionFile"`
		}
		if json.Unmarshal(command, &input) == nil && input.SessionFile != nil {
			data, err := savedSessionMessages(s.options.AgentDir, *input.SessionFile, input.Start, input.Limit, input.Roles)
			if err != nil {
				return ClientRouteResolution{Frames: [][]byte{marshalClientFailure("", kind, err.Error())}, Handled: true}
			}
			return ClientRouteResolution{Frames: [][]byte{marshalClientResponse("", kind, true, data, "")}, Handled: true}
		}
	}
	if kind == "kill" {
		var input struct {
			Reason  string  `json:"rlmLedgerDelete"`
			ChildID *string `json:"rlmChildId"`
		}
		if json.Unmarshal(command, &input) == nil && validRlmDeleteReason(input.Reason) {
			if err := s.tombstoneSavedRLMChild(ctx, selector, input.ChildID, RlmLedgerDeleteReason(input.Reason)); err != nil {
				return ClientRouteResolution{Frames: [][]byte{marshalClientFailure("", kind, "Failed to delete RLM subagent: "+err.Error())}, Handled: true}
			}
			return ClientRouteResolution{Frames: [][]byte{marshalClientResponse("", kind, true, nil, "")}, Handled: true}
		}
	}
	return ClientRouteResolution{Error: unknownActiveSession(selector)}
}

func validRlmDeleteReason(reason string) bool {
	switch reason {
	case "user", "parent-teardown", "revoked", "gc":
		return true
	default:
		return false
	}
}

// ClientKillIsPlain distinguishes an irreversible root kill from an RLM child-close cascade.
func ClientKillIsPlain(command json.RawMessage, descriptor WorkerDescriptor) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(command, &fields) != nil {
		return false
	}
	if _, markedChildClose := fields["rlmCloseReason"]; !markedChildClose {
		return true
	}
	var depth uint64
	_ = json.Unmarshal(descriptor.CreateCommand.Rest["rlmDepth"], &depth)
	return depth == 0
}

// reserveRoutedSessionName serializes a worker rename against sibling names in the same family.
func (s *Supervisor) reserveRoutedSessionName(worker *ResidentWorker, requested string) (*SessionNameReservation, error) {
	name := strings.TrimSpace(requested)
	if name == "" {
		return nil, fmt.Errorf("Session name must not be empty")
	}
	descriptor := worker.DescriptorSnapshot()
	var depth uint32
	_ = json.Unmarshal(descriptor.CreateCommand.Rest["rlmDepth"], &depth)
	var parentPath, parentID *string
	for _, key := range []string{"parentSessionPath", "parentSessionId"} {
		var value string
		if json.Unmarshal(descriptor.CreateCommand.Rest[key], &value) == nil && value != "" {
			if key == "parentSessionPath" {
				parentPath = &value
			} else {
				parentID = &value
			}
		}
	}
	scope := NameScope{Name: name, Depth: depth, ParentSessionID: parentID, ParentSessionPath: parentPath}
	key := ReservationKey(scope)
	s.mu.Lock()
	if _, occupied := s.pendingSessionNames[key]; occupied {
		s.mu.Unlock()
		return nil, fmt.Errorf("%s", NameUnavailableError(name, depth))
	}
	s.pendingSessionNames[key] = struct{}{}
	s.mu.Unlock()
	reservation := &SessionNameReservation{supervisor: s, key: key}
	conflict := false
	for _, resident := range s.registry.List() {
		if resident.WorkerID == worker.WorkerID {
			continue
		}
		other := resident.DescriptorSnapshot()
		if other.SessionName != name {
			continue
		}
		var otherDepth uint32
		_ = json.Unmarshal(other.CreateCommand.Rest["rlmDepth"], &otherDepth)
		var otherParent string
		_ = json.Unmarshal(other.CreateCommand.Rest["parentSessionPath"], &otherParent)
		if otherDepth == depth && ((parentPath == nil && otherParent == "") || (parentPath != nil && CanonicalSessionPath(*parentPath) == CanonicalSessionPath(otherParent))) {
			conflict = true
			break
		}
	}
	if !conflict && descriptor.SessionFile != "" {
		transcripts, err := core.DefaultTranscripts()
		if err != nil {
			reservation.Release()
			return nil, err
		}
		rows, err := transcripts.List(context.Background(), nil)
		if err != nil {
			reservation.Release()
			return nil, err
		}
		for _, row := range rows {
			if row.ID == core.SessionIDFromRef(descriptor.SessionFile) {
				continue
			}
			info, ok := ReadSessionInfo(row.ID)
			if !ok || info.Name == nil || *info.Name != name || info.RLMDepth != depth {
				continue
			}
			sameParent := (parentPath == nil && info.ParentSessionPath == nil) ||
				(parentPath != nil && info.ParentSessionPath != nil && core.SessionIDFromRef(*parentPath) == core.SessionIDFromRef(*info.ParentSessionPath))
			if sameParent {
				conflict = true
				break
			}
		}
	}
	if !conflict {
		s.rosterMu.Lock()
		for _, entry := range s.roster.Entries() {
			var other struct {
				Name   string  `json:"sessionName"`
				Path   string  `json:"sessionFile"`
				Depth  uint32  `json:"rlmDepth"`
				Parent *string `json:"parentSessionPath"`
			}
			if json.Unmarshal(entry.Summary, &other) != nil || other.Name != name || other.Depth != depth || CanonicalSessionPath(other.Path) == CanonicalSessionPath(descriptor.SessionFile) {
				continue
			}
			if (parentPath == nil && other.Parent == nil) || (parentPath != nil && other.Parent != nil && CanonicalSessionPath(*parentPath) == CanonicalSessionPath(*other.Parent)) {
				conflict = true
				break
			}
		}
		s.rosterMu.Unlock()
	}
	if conflict {
		reservation.Release()
		return nil, fmt.Errorf("%s", NameUnavailableError(name, depth))
	}
	return reservation, nil
}

func (s *Supervisor) noteClientAttached(commandType string, resident *ResidentWorker, attached *ClientSubscriptions, reportedID string) {
	activeID := reportedID
	if activeID == "" {
		activeID = resident.WorkerID
	}
	resident.mu.Lock()
	descriptor := resident.Descriptor
	resident.mu.Unlock()
	var sessionID, sessionFile *string
	if descriptor.RootSessionID != nil {
		sessionID = descriptor.RootSessionID
	}
	if descriptor.SessionFile != "" {
		file := descriptor.SessionFile
		sessionFile = &file
	}
	if err := s.RecordSessionBinding(activeID, sessionID, sessionFile); err != nil {
		s.logLine(err.Error())
	}
	attached.Attach(s.subscribers, activeID)
}
