package daemon

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	PeerGrantTTLLimitMS      int64 = 30000
	PeerGrantLimit                 = 1024
	PeerAuthFailed                 = "Peer authentication failed"
	PeerGrantInvalid               = "Peer transport grant is invalid"
	PeerCommandNotAllowed          = "Command is not allowed on this direct peer transport"
	PeerPurposeSessionClient       = "session_client"
	PeerPurposeWorker              = "worker"
)

// PeerGrant is a single-use credential bound to one worker and session.
type PeerGrant struct {
	GrantID          string
	Token            string
	WorkerInstanceID string
	ActiveSessionID  string
	Purpose          string
	ExpiresAt        string
	IssuerGeneration string
}
type GrantContext struct {
	WorkerInstanceID string
	ActiveSessionID  string
	SessionCreated   bool
}

// PeerGrantStore stores short-lived grants in memory only.
type PeerGrantStore struct {
	mu     sync.Mutex
	grants map[string]PeerGrant
}

func NewPeerGrantStore() *PeerGrantStore { return &PeerGrantStore{grants: map[string]PeerGrant{}} }
func validPeerPurpose(p string) bool     { return p == PeerPurposeSessionClient || p == PeerPurposeWorker }

type peerAuthPresentation struct {
	GrantID          string `json:"grantId"`
	Token            string `json:"token"`
	WorkerInstanceID string `json:"workerInstanceId"`
	Purpose          string `json:"purpose"`
}

func parsePeerAuth(payload json.RawMessage) (peerAuthPresentation, error) {
	var command struct {
		Type             string `json:"type"`
		GrantID          string `json:"grantId"`
		Token            string `json:"token"`
		WorkerInstanceID string `json:"workerInstanceId"`
		Purpose          string `json:"purpose"`
	}
	if err := json.Unmarshal(payload, &command); err != nil || command.Type != "" && command.Type != "peer_auth" {
		return peerAuthPresentation{}, errors.New(PeerAuthFailed)
	}
	return peerAuthPresentation{
		GrantID: command.GrantID, Token: command.Token,
		WorkerInstanceID: command.WorkerInstanceID, Purpose: command.Purpose,
	}, nil
}

func parsePeerGrantRegistration(payload json.RawMessage) (PeerGrant, error) {
	var command struct {
		Type  string    `json:"type"`
		Grant PeerGrant `json:"grant"`
	}
	if err := json.Unmarshal(payload, &command); err != nil || command.Type != "" && command.Type != "worker_register_peer_transport" {
		return PeerGrant{}, errors.New(PeerGrantInvalid)
	}
	return command.Grant, nil
}

func peerCommandAllowed(command string, payload json.RawMessage, grant PeerGrant) bool {
	return types.IsSessionPlaneDaemonCommand(command) && payloadTargetsSession(payload, grant.ActiveSessionID)
}

func peerAuthSuccessData(grant PeerGrant) map[string]any {
	return map[string]any{
		"workerInstanceId": grant.WorkerInstanceID,
		"activeSessionId":  grant.ActiveSessionID,
		"purpose":          grant.Purpose,
	}
}

func grantExpiry(v string) (int64, bool) {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

// Register sweeps expired grants and admits a grant only when all bounds match.
func (s *PeerGrantStore) Register(g PeerGrant, c GrantContext, generation string, nowMS uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := int64(nowMS)
	for id, p := range s.grants {
		e, ok := grantExpiry(p.ExpiresAt)
		if !ok || e <= now {
			delete(s.grants, id)
		}
	}
	expires, ok := grantExpiry(g.ExpiresAt)
	if !validPeerPurpose(g.Purpose) || g.GrantID == "" || g.Token == "" || g.WorkerInstanceID != c.WorkerInstanceID || !c.SessionCreated || g.ActiveSessionID != c.ActiveSessionID || len(s.grants) >= PeerGrantLimit || !ok || expires <= now || expires-now > PeerGrantTTLLimitMS || g.IssuerGeneration != generation {
		return errors.New(PeerGrantInvalid)
	}
	s.grants[g.GrantID] = g
	return nil
}

// Authenticate burns the grant before checking any presentation field.
func (s *PeerGrantStore) Authenticate(id, token, instance, purpose string, c GrantContext, nowMS uint64) (PeerGrant, error) {
	s.mu.Lock()
	g, ok := s.grants[id]
	delete(s.grants, id)
	s.mu.Unlock()
	if !ok {
		return PeerGrant{}, errors.New(PeerAuthFailed)
	}
	exp, valid := grantExpiry(g.ExpiresAt)
	a, b := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(g.Token))
	same := subtle.ConstantTimeCompare(a[:], b[:]) == 1
	if same && instance == g.WorkerInstanceID && g.WorkerInstanceID == c.WorkerInstanceID && purpose == g.Purpose && validPeerPurpose(g.Purpose) && valid && exp > int64(nowMS) {
		return g, nil
	}
	return PeerGrant{}, errors.New(PeerAuthFailed)
}

func (w *Worker) grantContext() GrantContext {
	w.lockCore()
	defer w.unlockCore()
	return GrantContext{
		WorkerInstanceID: w.Config.WorkerInstanceID,
		ActiveSessionID:  w.Config.ActiveSessionID,
		SessionCreated:   w.Core != nil && w.Core.Created,
	}
}

func (w *Worker) RegisterPeerGrant(grant PeerGrant, issuerGeneration string) error {
	if w == nil || w.peerGrants == nil {
		return errors.New(PeerGrantInvalid)
	}
	return w.peerGrants.Register(grant, w.grantContext(), issuerGeneration, uint64(time.Now().UnixMilli()))
}

func (w *Worker) AuthenticatePeerPayload(payload json.RawMessage) (PeerGrant, error) {
	if w == nil || w.peerGrants == nil {
		return PeerGrant{}, errors.New(PeerAuthFailed)
	}
	presentation, err := parsePeerAuth(payload)
	if err != nil {
		return PeerGrant{}, err
	}
	return w.peerGrants.Authenticate(presentation.GrantID, presentation.Token, presentation.WorkerInstanceID, presentation.Purpose, w.grantContext(), uint64(time.Now().UnixMilli()))
}

func workerPeerCommandAllowed(command string, payload json.RawMessage, grant PeerGrant) bool {
	if command != "worker_deliver_message" {
		return false
	}
	var target struct {
		ActiveSessionID string `json:"targetActiveSessionId"`
	}
	return json.Unmarshal(payload, &target) == nil && target.ActiveSessionID == grant.ActiveSessionID
}

func (c *workerConnection) getRole() workerConnectionRole {
	c.roleMu.Lock()
	defer c.roleMu.Unlock()
	return c.role
}

func (c *workerConnection) setRole(role workerConnectionRole) {
	c.roleMu.Lock()
	c.role = role
	c.roleMu.Unlock()
}
