package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestClientOwnedCreateUsesWireLifecycleForReuse(t *testing.T) {
	lifecycle := string(types.DaemonSessionLifecycleClientOwned)
	if err := ClientOwnedCreateConflict(lifecycle, "owner", "other", "active", "/saved"); err == nil {
		t.Fatal("client-owned create accepted a different owner")
	}
	if err := ClientOwnedCreateConflict(lifecycle, "owner", "owner", "active", "/saved"); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerOwnershipPromotionIsOwnedClientIdempotent(t *testing.T) {
	ownership := WorkerOwnership{ClientID: "client-a"}
	if !ownership.PromoteBy("client-a") || ownership.Owns("client-a") {
		t.Fatal("the owner should promote the worker and relinquish ownership")
	}
	if !ownership.PromoteBy("client-a") {
		t.Fatal("the promoting client may repeat promotion")
	}
	if ownership.PromoteBy("client-b") {
		t.Fatal("another client must not repeat the promotion")
	}
}

func TestMatchesWorkerSelectorRejectsQuarantinedAndEmptySelectors(t *testing.T) {
	identity := WorkerIdentity{RootActiveSessionID: "active", RootSessionID: "session"}
	if !MatchesWorkerSelector(identity, "session") {
		t.Fatal("the durable root session id should match")
	}
	if MatchesWorkerSelector(identity, "") || MatchesWorkerSelector(WorkerIdentity{RootActiveSessionID: "active", Quarantined: true}, "active") {
		t.Fatal("empty selectors and quarantined identities must never resolve")
	}
}
