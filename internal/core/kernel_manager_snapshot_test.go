package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRestoreDisposalPreservesSnapshotOnFailure(t *testing.T) {
	cases := []struct {
		name          string
		restoreFields json.RawMessage
		writeFailure  bool
		wantSnapshot  bool
	}{
		{name: "partial", restoreFields: json.RawMessage(`{"status":"ok","restored":["a"],"failed":[{"name":"b","reason":"bad value"}]}`)},
		{name: "failed", restoreFields: json.RawMessage(`{"status":"error","reason":"restore failed"}`)},
		{name: "write failure", writeFailure: true},
		{name: "complete", restoreFields: json.RawMessage(`{"status":"ok","restored":["a"],"failed":[]}`), wantSnapshot: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := KernelSnapshotConfig{Path: filepath.Join(dir, "state"), ManifestPath: filepath.Join(dir, "manifest")}
			for _, path := range []string{cfg.Path, cfg.ManifestPath} {
				if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			i := NewInner(KernelManagerOptions{Snapshot: &cfg})
			i.guarded.lifecycle.transition(lifecycleRunningValue())
			var requests []string
			i.writeProtocolFrame = func(frame json.RawMessage) error {
				var req struct {
					Type string `json:"type"`
					ID   string `json:"id"`
				}
				if err := json.Unmarshal(frame, &req); err != nil {
					return err
				}
				if req.Type == "interrupt" {
					return nil
				}
				requests = append(requests, req.Type)
				switch req.Type {
				case "restore":
					if tc.writeFailure {
						return fmt.Errorf("restore write failed")
					}
					i.handleDone(req.ID, tc.restoreFields)
				case "snapshot":
					for _, path := range []string{cfg.Path, cfg.ManifestPath} {
						if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
							return err
						}
					}
					i.handleDone(req.ID, json.RawMessage(`{"status":"ok","saved":["a"],"skipped":[],"bytes":11}`))
				default:
					return fmt.Errorf("unexpected request %q", req.Type)
				}
				return nil
			}
			i.performRestore(false)
			if _, err := i.shutdown(KernelShutdownOptions{Snapshot: true}); err != nil {
				t.Fatal(err)
			}
			wantRequests, wantContent := []string{"restore"}, "original"
			if tc.wantSnapshot {
				wantRequests, wantContent = []string{"restore", "snapshot"}, "replacement"
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("requests = %v, want %v", requests, wantRequests)
			}
			for _, path := range []string{cfg.Path, cfg.ManifestPath} {
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != wantContent {
					t.Errorf("%s = %q, want %q", path, got, wantContent)
				}
			}
		})
	}
}

func TestSnapshotAndRestoreDefaultMissingOrNullFields(t *testing.T) {
	for _, fields := range []string{
		`{"status":"ok"}`,
		`{"status":"ok","saved":null,"skipped":null,"pruned":null,"bytes":null,"restored":null,"failed":null}`,
	} {
		t.Run(fields, func(t *testing.T) {
			dir := t.TempDir()
			cfg := KernelSnapshotConfig{Path: filepath.Join(dir, "state"), ManifestPath: filepath.Join(dir, "manifest")}
			i := NewInner(KernelManagerOptions{Snapshot: &cfg})
			i.guarded.lifecycle.transition(lifecycleRunningValue())
			i.writeProtocolFrame = func(frame json.RawMessage) error {
				var req struct {
					Type string `json:"type"`
					ID   string `json:"id"`
				}
				if err := json.Unmarshal(frame, &req); err != nil {
					return err
				}
				if req.Type != "snapshot" && req.Type != "restore" {
					return fmt.Errorf("unexpected request %q", req.Type)
				}
				i.handleDone(req.ID, json.RawMessage(fields))
				return nil
			}
			wantSnapshot := &SnapshotResult{Saved: []string{}, Skipped: []SnapshotSkip{}, Path: cfg.Path}
			if got := i.captureSnapshot(nil, false); !reflect.DeepEqual(got, wantSnapshot) {
				t.Errorf("snapshot = %#v, want %#v", got, wantSnapshot)
			}
			wantRestore := &RestoreResult{Restored: []string{}, Failed: []SnapshotSkip{}, Path: cfg.Path}
			if got := i.performRestore(false); !reflect.DeepEqual(got, wantRestore) {
				t.Errorf("restore = %#v, want %#v", got, wantRestore)
			}
		})
	}
}

func TestFreshCaptureDoesNotShareResultSlices(t *testing.T) {
	dir := t.TempDir()
	cfg := KernelSnapshotConfig{Path: filepath.Join(dir, "state"), ManifestPath: filepath.Join(dir, "manifest")}
	for _, path := range []string{cfg.Path, cfg.ManifestPath} {
		if err := os.WriteFile(path, []byte("snapshot"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	i := NewInner(KernelManagerOptions{Snapshot: &cfg})
	pruned := []string{"removed"}
	result := SnapshotResult{Saved: []string{"saved"}, Skipped: []SnapshotSkip{{Name: "skipped", Reason: "reason"}}, Pruned: &pruned, Path: cfg.Path}
	i.recordCaptureFreshness(cfg, result, 0, 0, 0)
	result.Saved[0] = "changed"
	result.Skipped[0].Name = "changed"
	pruned[0] = "changed"
	want := SnapshotResult{Saved: []string{"saved"}, Skipped: []SnapshotSkip{{Name: "skipped", Reason: "reason"}}, Path: cfg.Path}
	got := i.freshCapture(false)
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("first fresh capture = %#v, want %#v", got, want)
	}
	got.Saved[0] = "changed again"
	got.Skipped[0].Name = "changed again"
	got = i.freshCapture(false)
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("second fresh capture = %#v, want %#v", got, want)
	}
	if (*i.guarded.captureFreshness.result.Pruned)[0] != "removed" {
		t.Fatal("cached pruned names share caller slice")
	}
}

func TestSnapshotStatProbeKeepsClaimUntilBlockedStatReturns(t *testing.T) {
	var claim atomic.Bool
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var once sync.Once
	stat := func(string) *ManifestStat {
		once.Do(func() { close(started); <-release })
		return nil
	}
	go func() {
		statsAfterCommit(&claim, KernelSnapshotConfig{}, stat)
		close(finished)
	}()
	<-started
	<-finished
	if !claim.Load() {
		close(release)
		t.Fatal("timed-out stat released its claim while still running")
	}
	payload, manifest := statsAfterCommit(&claim, KernelSnapshotConfig{}, stat)
	if payload != nil || manifest != nil {
		t.Fatal("contended probe returned stats")
	}
	close(release)
}

func TestFreshCaptureDoesNotSkipQueuedExecution(t *testing.T) {
	dir := t.TempDir()
	cfg := KernelSnapshotConfig{Path: filepath.Join(dir, "state"), ManifestPath: filepath.Join(dir, "manifest")}
	for _, path := range []string{cfg.Path, cfg.ManifestPath} {
		if err := os.WriteFile(path, []byte("snapshot"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	i := NewInner(KernelManagerOptions{Snapshot: &cfg})
	i.recordCaptureFreshness(cfg, SnapshotResult{Path: cfg.Path}, 0, 0, 0)
	i.executionQueue.Lock()
	defer i.executionQueue.Unlock()
	if got := i.freshCapture(false); got != nil {
		t.Fatalf("fresh capture skipped an in-flight execution: %#v", got)
	}
}
