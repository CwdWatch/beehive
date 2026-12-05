package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const peerGrantRegistrationTimeout = 3 * time.Second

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

func (s *Supervisor) issueDirectTransport(ctx context.Context, selector string) (PeerTransportTicket, error) {
	resident, err := s.registry.Resolve(selector)
	if err != nil {
		return PeerTransportTicket{}, err
	}
	return s.mintPeerTransportTicket(ctx, resident, PeerGrantSessionClient)
}

func (s *Supervisor) issueWorkerPeerTransport(ctx context.Context, workerToken, targetID string) (PeerTransportTicket, error) {
	requester := s.registry.FindByToken(workerToken)
	if requester == nil {
		return PeerTransportTicket{}, fmt.Errorf("Worker authentication failed")
	}
	target, err := s.registry.Resolve(targetID)
	if err != nil {
		return PeerTransportTicket{}, err
	}
	if requester == target {
		return PeerTransportTicket{}, fmt.Errorf("Agent messaging cannot target the sending session")
	}
	return s.mintPeerTransportTicket(ctx, target, PeerGrantWorker)
}

func (s *Supervisor) mintPeerTransportTicket(ctx context.Context, resident *ResidentWorker, purpose PeerGrantPurpose) (PeerTransportTicket, error) {
	if s.isStopping(resident) {
		return PeerTransportTicket{}, fmt.Errorf("Supervisor is shutting down")
	}
	if !resident.PeerTransportCapable() {
		return PeerTransportTicket{}, fmt.Errorf("Session worker does not support direct peer transport")
	}
	state := resident.RouteState()
	descriptor := resident.DescriptorSnapshot()
	if !state.Connected || descriptor.Lifecycle != "ready" || s.isStopping(resident) {
		effective := EffectiveWorkerState(state.Connected, descriptor.Lifecycle, s.isStopping(resident))
		return PeerTransportTicket{}, fmt.Errorf("Session worker is %s", effective)
	}
	if descriptor.WorkerInstanceID == nil || *descriptor.WorkerInstanceID == "" {
		return PeerTransportTicket{}, fmt.Errorf("Direct transport requires an exact worker process identity")
	}
	if descriptor.PID == 0 || descriptor.PID > uint64(^uint32(0)) || !types.IsProcessAlive(uint32(descriptor.PID)) {
		return PeerTransportTicket{}, fmt.Errorf("Direct transport worker process identity is not current")
	}
	if descriptor.ProcessStartID != nil {
		actual := types.ProcessStartID(uint32(descriptor.PID))
		if actual == nil || *actual != *descriptor.ProcessStartID {
			return PeerTransportTicket{}, fmt.Errorf("Direct transport worker process identity is not current")
		}
	}
	socketInfo, err := os.Lstat(descriptor.SocketPath)
	if err != nil || socketInfo.Mode()&os.ModeSocket == 0 {
		return PeerTransportTicket{}, fmt.Errorf("Direct transport requires an exact worker socket identity")
	}
	identity := types.SocketIdentityAt(descriptor.SocketPath)
	if identity == nil {
		return PeerTransportTicket{}, fmt.Errorf("Direct transport requires an exact worker socket identity")
	}
	grant := MintPeerGrant(*descriptor.WorkerInstanceID, resident.WorkerID, purpose, time.Now(), fmt.Sprintf("sup:%d", os.Getpid()))
	grantJSON := map[string]any{"grantId": grant.GrantID, "token": grant.Token, "expiresAt": grant.ExpiresAt, "purpose": grant.Purpose, "workerInstanceId": grant.WorkerInstanceID, "activeSessionId": grant.ActiveSessionID, "issuerGeneration": grant.IssuerGeneration}
	payload, err := json.Marshal(map[string]any{"grant": grantJSON})
	if err != nil {
		return PeerTransportTicket{}, err
	}
	response, err := s.routeCommandTyped(ctx, resident, "worker_register_peer_transport", payload, peerGrantRegistrationTimeout, SupervisorInternal)
	if err != nil {
		return PeerTransportTicket{}, err
	}
	if !response.Success {
		if response.Error != nil {
			return PeerTransportTicket{}, fmt.Errorf("%s", *response.Error)
		}
		return PeerTransportTicket{}, fmt.Errorf("Peer transport grant is invalid")
	}
	return PeerTransportTicket{Purpose: grant.Purpose, SocketPath: descriptor.SocketPath, SocketIdentity: identity, WorkerInstanceID: grant.WorkerInstanceID, ActiveSessionID: grant.ActiveSessionID, GrantID: grant.GrantID, Token: grant.Token, ExpiresAt: grant.ExpiresAt}, nil
}
