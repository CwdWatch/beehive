package daemon

import (
	"sync/atomic"
	"testing"
)

func TestRunBoundedRunsAllJobsWithinLimitAndSurvivesPanic(t *testing.T) {
	var active, maxSeen, ran atomic.Int64
	jobs := make([]func(), 16)
	for i := range jobs {
		index := i
		jobs[i] = func() {
			if index == 2 {
				panic("one job may fail")
			}
			n := active.Add(1)
			for old := maxSeen.Load(); n > old && !maxSeen.CompareAndSwap(old, n); old = maxSeen.Load() {
			}
			ran.Add(1)
			active.Add(-1)
		}
	}
	runBounded(jobs, 3)
	if ran.Load() != 15 {
		t.Fatalf("ran %d jobs", ran.Load())
	}
	if maxSeen.Load() > 3 {
		t.Fatalf("concurrency %d exceeds limit", maxSeen.Load())
	}
}
