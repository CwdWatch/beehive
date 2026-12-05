package daemon

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
)

// isTransportCommand reports whether this command belongs to this routing stage.
func isTransportCommand(commandType string) bool {
	switch commandType {
	case "get_direct_worker_transport", "get_worker_peer_transport", "list_persistent_shells", "get_provider_status", "tail_persistent_shell", "kill_persistent_shell":
		return true
	default:
		return false
	}
}

// TransportCommand identifies worker transport and persistent-shell operations.
func TransportCommand(commandType string) bool { return isTransportCommand(commandType) }

// executeTransportClientCommand handles direct-transport ticket and persistent-shell commands.
func (s *Supervisor) executeTransportClientCommand(request clientCommandContext) (ClientDispatchResult, bool) {
	id, commandType := request.envelope.ID, request.envelope.Type
	respond := func(data any, err error) ClientDispatchResult {
		if err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(id, commandType, err.Error())}}
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(id, commandType, true, data, "")}}
	}
	switch request.command.Type {
	case "get_direct_worker_transport":
		var args struct {
			ActiveSessionID string `json:"activeSessionId"`
		}
		if err := json.Unmarshal(request.command.Payload, &args); err != nil {
			return respond(nil, err), true
		}
		ticket, err := s.issueDirectTransport(request.ctx, args.ActiveSessionID)
		return respond(ticket, err), true
	case "get_worker_peer_transport":
		var args struct {
			WorkerToken           string `json:"workerToken"`
			TargetActiveSessionID string `json:"targetActiveSessionId"`
		}
		if err := json.Unmarshal(request.command.Payload, &args); err != nil {
			return respond(nil, err), true
		}
		ticket, err := s.issueWorkerPeerTransport(request.ctx, args.WorkerToken, args.TargetActiveSessionID)
		return respond(ticket, err), true
	case "list_persistent_shells":
		agentDir := s.options.AgentDir
		line := <-RespondPersistentShell(id, commandType, func() (any, error) { return map[string]any{"activities": PersistentShellRows(agentDir)}, nil })
		return ClientDispatchResult{Frames: [][]byte{line}}, true
	case "tail_persistent_shell":
		var args struct {
			ShellID string `json:"shellId"`
			Lines   uint32 `json:"lines"`
		}
		if err := json.Unmarshal(request.command.Payload, &args); err != nil {
			return respond(nil, err), true
		}
		agentDir := s.options.AgentDir
		line := <-RespondPersistentShell(id, commandType, func() (any, error) {
			tail, err := PersistentShellOutputTail(agentDir, args.ShellID, int(args.Lines))
			if err != nil || tail == nil {
				return nil, err
			}
			return map[string]any{"shellId": args.ShellID, "tail": *tail}, nil
		})
		return ClientDispatchResult{Frames: [][]byte{line}}, true
	case "kill_persistent_shell":
		var args struct {
			ShellID string `json:"shellId"`
		}
		if err := json.Unmarshal(request.command.Payload, &args); err != nil {
			return respond(nil, err), true
		}
		agentDir := s.options.AgentDir
		line := <-RespondPersistentShell(id, commandType, func() (any, error) {
			known, err := KillPersistentShell(agentDir, args.ShellID)
			if err != nil || !known {
				return nil, err
			}
			return map[string]any{"shellId": args.ShellID}, nil
		})
		return ClientDispatchResult{Frames: [][]byte{line}}, true
	case "get_provider_status":
		var args struct {
			Refresh bool `json:"refresh"`
		}
		if err := json.Unmarshal(request.command.Payload, &args); err != nil {
			return respond(nil, err), true
		}
		policy := core.ProviderStatusUseCache
		if args.Refresh {
			policy = core.ProviderStatusRefetch
		}
		providers := core.ProviderStatuses(s.options.AgentDir, policy)
		s.noteProviderStatusViewed(providers, args.Refresh)
		return respond(map[string]any{"providers": providers}, nil), true
	default:
		return ClientDispatchResult{}, false
	}
}
