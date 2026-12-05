package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

const PeerTransportGrantTTLMS uint64 = 10000

type PeerGrantPurpose string

const (
	PeerGrantSessionClient PeerGrantPurpose = "session_client"
	PeerGrantWorker        PeerGrantPurpose = "worker"
)

type PeerTransportTicket struct {
	Purpose          string `json:"purpose"`
	SocketPath       string `json:"socketPath"`
	SocketIdentity   any    `json:"socketIdentity"`
	WorkerInstanceID string `json:"workerInstanceId"`
	ActiveSessionID  string `json:"activeSessionId"`
	GrantID          string `json:"grantId"`
	Token            string `json:"token"`
	ExpiresAt        string `json:"expiresAt"`
}

// MintPeerGrant creates a grant with an expiry within the 10-second registration window.
func MintPeerGrant(workerInstanceID, activeSessionID string, purpose PeerGrantPurpose, now time.Time, issuerGeneration string) PeerGrant {
	return PeerGrant{
		GrantID:   uuid.NewString(),
		Token:     strings.ReplaceAll(uuid.NewString(), "-", ""),
		ExpiresAt: time.UnixMilli(now.UnixMilli() + int64(PeerTransportGrantTTLMS)).UTC().Format("2006-01-02T15:04:05.000Z"),
		Purpose:   string(purpose), WorkerInstanceID: workerInstanceID, ActiveSessionID: activeSessionID,
		IssuerGeneration: issuerGeneration,
	}
}

// EffectiveWorkerState matches the supervisor's externally reported availability state.
func EffectiveWorkerState(connected bool, lifecycle string, stopping bool) string {
	if stopping {
		return "stopping"
	}
	if lifecycle == "failed" {
		return "failed"
	}
	if lifecycle == "ready" && !connected {
		return "recovering"
	}
	switch lifecycle {
	case "starting", "ready", "recovering", "failed":
		return lifecycle
	default:
		return fmt.Sprintf("%s", lifecycle)
	}
}

const peerGrantRegistrationTimeout = 3 * time.Second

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
