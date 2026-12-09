package daemon

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestLeaseReleaseWaitsForLongMutation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	lease, err := AcquireRuntimeSessionLease(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	unblock := make(chan struct{})
	mutationDone := make(chan error, 1)
	go func() {
		mutationDone <- lease.WithOwnedMutation(path, func() error {
			close(entered)
			<-unblock
			return nil
		})
	}()
	<-entered
	releaseDone := make(chan struct{})
	go func() { lease.Release(); close(releaseDone) }()
	// The former 10-second deadline dropped ownership while a mutation still ran.
	timer := time.NewTimer(11 * time.Second)
	defer timer.Stop()
	select {
	case <-releaseDone:
		close(unblock)
		<-mutationDone
		t.Fatal("lease released while its mutation was in flight")
	case <-timer.C:
	}
	other, err := AcquireRuntimeSessionLease(path, dir)
	if other != nil {
		other.Release()
	}
	var active *SessionAlreadyActiveError
	if !errors.As(err, &active) {
		close(unblock)
		<-mutationDone
		t.Fatalf("concurrent owner was not rejected: %v", err)
	}
	close(unblock)
	if err := <-mutationDone; err != nil {
		t.Fatal(err)
	}
	<-releaseDone
	other, err = AcquireRuntimeSessionLease(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	other.Release()
}
