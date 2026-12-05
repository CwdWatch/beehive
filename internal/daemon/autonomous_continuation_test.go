package daemon

import "testing"

func TestAutonomousContinuationGateHoldsAndReleasesOnce(t *testing.T) {
	live := 1
	var admitted []string
	g := &AutonomousContinuationGate{}
	g.SetBackgroundBashProbe(func() int { return live })
	g.SetHooks(func(text string) { admitted = append(admitted, text) }, nil)
	if g.Hold("continue") || !g.Held() {
		t.Fatal("live work must hold continuation")
	}
	if g.WorkSettled() || len(admitted) != 0 {
		t.Fatal("live work must not release")
	}
	live = 0
	if !g.WorkSettled() || g.Held() {
		t.Fatal("settlement must consume held continuation")
	}
	if len(admitted) != 1 || admitted[0] != "continue" {
		t.Fatalf("unexpected admissions: %v", admitted)
	}
	if g.WorkSettled() || len(admitted) != 1 {
		t.Fatal("continuation must release only once")
	}
}

func TestAutonomousContinuationGateClearPurgesAndDropsHeldText(t *testing.T) {
	live, purged, admitted := 1, 0, 0
	g := &AutonomousContinuationGate{}
	g.SetBackgroundBashProbe(func() int { return live })
	g.SetHooks(func(string) { admitted++ }, func() { purged++ })
	g.Hold("withdrawn")
	g.Clear()
	live = 0
	if g.WorkSettled() || g.Held() {
		t.Fatal("cleared continuation must not be released")
	}
	if admitted != 0 || purged != 1 {
		t.Fatalf("admitted=%d purged=%d", admitted, purged)
	}
}
