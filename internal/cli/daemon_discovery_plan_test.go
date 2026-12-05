package cli

import "testing"

func testDaemon(path string, status DaemonStatus, def bool, pid *int, sessions *int) DaemonInfo {
	return DaemonInfo{SocketPath: path, Status: status, IsDefault: def, PID: pid, SessionCount: sessions}
}
func actionKinds(actions []ReapAction) []ReapActionKind {
	out := make([]ReapActionKind, len(actions))
	for i, a := range actions {
		out[i] = a.Kind
	}
	return out
}
func TestPlanReapProtectsDefaultBusyAndUnknownDaemons(t *testing.T) {
	p1, p2 := 1, 2
	zero, three := 0, 3
	ds := []DaemonInfo{testDaemon("/d/default", DaemonOrphanFile, true, nil, nil), testDaemon("/d/current", DaemonCurrent, false, &p1, &zero), testDaemon("/d/busy", DaemonCurrent, false, &p2, &three), testDaemon("/d/unknown", DaemonCurrent, false, nil, nil)}
	got := actionKinds(PlanReap(ds, false))
	want := []ReapActionKind{ReapRemoveFile, ReapShutdown, ReapSkip, ReapSkip}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions=%v", got)
		}
	}
	if PlanReap(ds, false)[2].Reason != "has 3 session(s)" || PlanReap(ds, false)[3].Reason != "has unknown session(s)" {
		t.Fatal("unexpected skip reasons")
	}
}
func TestPlanReapRequiresForceAndUniquePID(t *testing.T) {
	p := 9
	d := testDaemon("/d/hung", DaemonUnreachable, false, &p, nil)
	if got := PlanReap([]DaemonInfo{d}, false); got[0].Kind != ReapSkip || got[0].Reason != `unreachable; use "beehive shutdown --force" to stop it` {
		t.Fatalf("without force: %#v", got)
	}
	if got := PlanReap([]DaemonInfo{d}, true); got[0].Kind != ReapKill {
		t.Fatalf("with force: %#v", got)
	}
	other := d
	other.SocketPath = "/d/other"
	if got := PlanReap([]DaemonInfo{d, other}, true); got[0].Kind != ReapSkip || got[0].Reason != "unreachable; pid 9 also backs another daemon, not killing" {
		t.Fatalf("shared pid: %#v", got)
	}
}
func TestPlanShutdownAllHandlesWorkerHostsAndForce(t *testing.T) {
	orphan := testDaemon("/d/orphan", DaemonOrphanFile, true, nil, nil)
	p := 3
	live := testDaemon("/d/live", DaemonCurrent, false, &p, nil)
	hung := testDaemon("/d/hung", DaemonUnreachable, false, &p, nil)
	without := PlanShutdownAll([]DaemonInfo{orphan, live, hung}, false)
	want := []ReapActionKind{ReapRemoveFile, ReapShutdown, ReapSkip}
	for i, w := range want {
		if without[i].Kind != w {
			t.Fatalf("actions=%#v", without)
		}
	}
	if got := PlanShutdownAll([]DaemonInfo{hung}, true); got[0].Kind != ReapKill {
		t.Fatalf("forced: %#v", got)
	}
	info := testDaemon("/d/worker", DaemonUnreachable, false, nil, nil)
	workers := true
	info.HasTrackedWorkers = &workers
	if got := PlanShutdownAll([]DaemonInfo{info}, false); got[0].Kind != ReapSkip || got[0].Reason != "has unreachable workers; use --force to kill" {
		t.Fatalf("worker host: %#v", got)
	}
}
func TestPlanShutdownConfirmationUsesFlagsAndTTY(t *testing.T) {
	cases := []struct {
		count            int
		json, force, tty bool
		want             ShutdownConfirmationPlan
	}{{0, false, false, false, ShutdownConfirmationNone}, {2, false, true, false, ShutdownConfirmationNone}, {2, true, false, true, ShutdownConfirmationJSONError}, {2, false, false, false, ShutdownConfirmationTTYError}, {2, false, false, true, ShutdownConfirmationPrompt}}
	for _, tc := range cases {
		if got := PlanShutdownConfirmation(tc.count, tc.json, tc.force, tc.tty); got != tc.want {
			t.Errorf("plan(%+v)=%v want %v", tc, got, tc.want)
		}
	}
}
