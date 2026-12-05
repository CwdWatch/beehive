package daemon

// WorkerOwnership records the client that created a session worker.
type WorkerOwnership struct {
	ClientID              string `json:"ownerClientId,omitempty"`
	Promoted              bool   `json:"promoted"`
	PromotedOwnerClientID string `json:"promotedOwnerClientId,omitempty"`
}

// Owns reports whether the client may operate on this owned worker.
func (o WorkerOwnership) Owns(clientID string) bool {
	return clientID != "" && !o.Promoted && o.ClientID == clientID
}

// PromoteBy clears ownership and records the client allowed to repeat promotion.
// Repeated promotion is idempotent only for that same client.
func (o *WorkerOwnership) PromoteBy(clientID string) bool {
	if clientID == "" {
		return false
	}
	if o.ClientID == clientID && !o.Promoted {
		o.ClientID = ""
		o.Promoted = true
		o.PromotedOwnerClientID = clientID
		return true
	}
	return o.Promoted && o.ClientID == "" && o.PromotedOwnerClientID == clientID
}

// Promote clears the owner so the session continues after its creating client disconnects.
func (o *WorkerOwnership) Promote() {
	o.ClientID = ""
	o.Promoted = true
	o.PromotedOwnerClientID = ""
}

// WorkerIdentity identifies the root session selectors accepted by supervisor operations.
type WorkerIdentity struct {
	RootActiveSessionID string
	RootSessionID       string
	Quarantined         bool
}

// MatchesWorkerSelector mirrors direct root-session matching and excludes quarantined identities.
func MatchesWorkerSelector(identity WorkerIdentity, selector string) bool {
	if identity.Quarantined || selector == "" {
		return false
	}
	return identity.RootActiveSessionID == selector || (identity.RootSessionID != "" && identity.RootSessionID == selector)
}
