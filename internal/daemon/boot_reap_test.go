package daemon

import (
	"context"
	"testing"
	"time"
)

func TestReapProcessIdentityAndEscalation(t *testing.T) {
	target := ReapTarget{PID: 9, StartID: "start"}
	alive := true
	signals := []bool{}
	identity := func(ReapTarget) bool { return true }
	probe := func(uint32) bool { return alive }
	signal := func(_ uint32, kill bool) bool {
		signals = append(signals, kill)
		if kill {
			alive = false
		}
		return true
	}
	result := ReapProcess(context.Background(), target, identity, probe, signal, time.Millisecond, time.Millisecond)
	if result != ReapKill || len(signals) != 2 || signals[0] || !signals[1] {
		t.Fatalf("unexpected escalation result %v signals %v", result, signals)
	}
}
func TestProductWorkerArgvShape(t *testing.T) {
	if !IsWorkerArgv([]string{"/usr/bin/beehive", "worker"}) {
		t.Fatal("worker argv rejected")
	}
	if IsWorkerArgv([]string{"/usr/bin/beehive", "daemon"}) || IsWorkerArgv([]string{"/usr/bin/python", "worker"}) {
		t.Fatal("non-worker argv accepted")
	}
	if !IsWorkerArgv([]string{"/tmp/beehive", "worker"}) {
		t.Fatal("product worker argv rejected by its executable path")
	}
}
