package daemon

import "testing"

func TestInputPauseLeaseDedupeAndOwnership(t *testing.T) {
	var pauses InputPauseTable
	first := pauses.Acquire("s", "owner", "key")
	if second := pauses.Acquire("s", "owner", "key"); second != first {
		t.Fatalf("duplicate lease id %q != %q", second, first)
	}
	if got := pauses.Release(first, "other", "s"); got != PauseOwnedByAnotherClient {
		t.Fatalf("foreign release: %v", got)
	}
	if !pauses.Paused() {
		t.Fatal("foreign release lifted pause")
	}
	if got := pauses.Release(first, "owner", "another-session"); got != PauseOwnedByAnotherClient {
		t.Fatalf("wrong-session release: %v", got)
	}
	if !pauses.Paused() {
		t.Fatal("wrong-session release lifted pause")
	}
	if got := pauses.Release(first, "owner", "s"); got != PauseReleased || pauses.Paused() {
		t.Fatalf("owned release: %v", got)
	}
}
