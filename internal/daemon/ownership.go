package daemon

// WorkerOwnership records the client that created a session worker.
type WorkerOwnership struct {
	ClientID string `json:"ownerClientId,omitempty"`
	Promoted bool   `json:"promoted"`
}

// Owns reports whether the client may operate on this owned worker.
func (o WorkerOwnership) Owns(clientID string) bool {
	return !o.Promoted && o.ClientID != "" && o.ClientID == clientID
}

// Promote clears the owner so the session continues after its creating client disconnects.
func (o *WorkerOwnership) Promote() { o.ClientID = ""; o.Promoted = true }

// WorkerIdentity identifies the root session selectors accepted by supervisor operations.
type WorkerIdentity struct {
	RootActiveSessionID string
	RootSessionID       string
	Quarantined         bool
}

// MatchesWorkerSelector mirrors direct root-session matching and excludes quarantined identities.
func MatchesWorkerSelector(identity WorkerIdentity, selector string) bool {
	if identity.Quarantined {
		return false
	}
	return identity.RootActiveSessionID == selector || (identity.RootSessionID != "" && identity.RootSessionID == selector)
}
