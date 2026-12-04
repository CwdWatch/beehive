package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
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

func randomHex(bytes int) string {
	data := make([]byte, bytes)
	if _, err := rand.Read(data); err != nil {
		panic(err)
	}
	return hex.EncodeToString(data)
}

// MintPeerGrant creates a grant with an expiry within the 10-second registration window.
func MintPeerGrant(workerInstanceID, activeSessionID string, purpose PeerGrantPurpose, now time.Time, issuerGeneration string) PeerGrant {
	return PeerGrant{GrantID: randomHex(16), Token: randomHex(16), ExpiresAt: now.Add(time.Duration(PeerTransportGrantTTLMS) * time.Millisecond).UTC().Format(time.RFC3339Nano), Purpose: string(purpose), WorkerInstanceID: workerInstanceID, ActiveSessionID: activeSessionID, IssuerGeneration: issuerGeneration}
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
