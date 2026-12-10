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
