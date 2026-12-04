package daemon

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestPersistStopIntentsRespectDurabilityAndRollback(t *testing.T) {
	now := "2026-12-04T22:00:00Z"
	t.Run("root archive intent precedes transition", func(t *testing.T) {
		d := &StopCleanupDescriptor{}
		transitioned := false
		if err := PersistRootStopIntent(d, now, func(got *StopCleanupDescriptor) error {
			if got.StopRequestedAt == nil || *got.StopRequestedAt != now || got.ArchiveOnStop == nil || !*got.ArchiveOnStop {
				t.Fatal("persist did not observe durable archive intent")
			}
			return nil
		}, func() { transitioned = true }); err != nil {
			t.Fatal(err)
		}
		if !transitioned {
			t.Fatal("successful persistence did not transition worker")
		}
	})
	t.Run("root persistence failure blocks transition", func(t *testing.T) {
		d := &StopCleanupDescriptor{}
		transitioned := false
		err := PersistRootStopIntent(d, now, func(*StopCleanupDescriptor) error { return errors.New("disk") }, func() { transitioned = true })
		if err == nil || transitioned {
			t.Fatal("failed persistence must fail without transition")
		}
	})
	t.Run("new stop intent rolls back on persistence failure", func(t *testing.T) {
		d := &StopCleanupDescriptor{ArchiveOnStop: stopCleanupTestBool(true)}
		transitioned := false
		err := PersistSessionStopIntent(d, now, func(*StopCleanupDescriptor) error { return errors.New("disk") }, func() { transitioned = true })
		if err == nil || transitioned || d.StopRequestedAt != nil || d.ArchiveOnStop == nil || !*d.ArchiveOnStop {
			t.Fatal("failed first persistence must restore prior in-memory descriptor")
		}
	})
	t.Run("existing durable stop intent tolerates rewrite failure", func(t *testing.T) {
		d := &StopCleanupDescriptor{StopRequestedAt: stopCleanupTestString("earlier"), ArchiveOnStop: stopCleanupTestBool(false)}
		transitioned := false
		if err := PersistSessionStopIntent(d, now, func(*StopCleanupDescriptor) error { return errors.New("disk") }, func() { transitioned = true }); err != nil {
			t.Fatal(err)
		}
		if !transitioned || d.StopRequestedAt == nil || *d.StopRequestedAt != "earlier" || d.ArchiveOnStop == nil || *d.ArchiveOnStop {
			t.Fatal("known durable intent should remain and permit transition")
		}
	})
}

func TestLiveSessionFilesCanonicalizesAndSkipsEmptyEntries(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.jsonl")
	live := LiveSessionFiles([]string{file, ""})
	if len(live) != 1 {
		t.Fatalf("expected one canonical live file, got %v", live)
	}
	if _, ok := live[CanonicalSessionPath(file)]; !ok {
		t.Fatalf("canonical session path missing: %v", live)
	}
}

func stopCleanupTestBool(value bool) *bool       { return &value }
func stopCleanupTestString(value string) *string { return &value }
