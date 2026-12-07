package core

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBootstrapFailureReportsTracebackAndInvalidatesProbe(t *testing.T) {
	cacheFile := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(cacheFile, []byte("cached"), 0600); err != nil {
		t.Fatal(err)
	}
	runtimeProbeMemo.Lock()
	runtimeProbeMemo.paths["test"] = cacheFile
	runtimeProbeMemo.Unlock()
	err := bootstrapFailure(ExecuteResult{Status: ExecuteStatusError, Stderr: "stderr", Error: &KernelErrorInfo{Traceback: []string{"frame", "exception"}}}, false)
	if got, want := err.Error(), "Failed to initialize rlm runtime in the Python kernel:\nstderr\nframe\nexception"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Fatalf("probe cache file remains: %v", err)
	}
	err = bootstrapFailure(ExecuteResult{Status: ExecuteStatusAborted}, false)
	if !strings.Contains(err.Error(), fmt.Sprintf("did not finish within %dms", BOOTSTRAP_EXECUTION_TIMEOUT_MS)) {
		t.Fatalf("missing timeout explanation: %v", err)
	}
	err = bootstrapFailure(ExecuteResult{Status: ExecuteStatusAborted}, true)
	if strings.Contains(err.Error(), "did not finish within") {
		t.Fatalf("dispose was reported as timeout: %v", err)
	}
}

func TestKernelBootConcurrencyOverride(t *testing.T) {
	t.Setenv("BEEHIVE_MAX_CONCURRENT_KERNEL_BOOTS", "")
	fallback := kernelBootConcurrency()
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"2", 2},
		{"+2", fallback},
		{strconv.FormatUint(uint64(^uint(0)), 10), 64},
	} {
		t.Setenv("BEEHIVE_MAX_CONCURRENT_KERNEL_BOOTS", tc.value)
		if got := kernelBootConcurrency(); got != tc.want {
			t.Errorf("override %q: got %d, want %d", tc.value, got, tc.want)
		}
	}
}

func TestProvisionerReportsFailedRestoreOnlyForExistingSnapshotOnLiveBoot(t *testing.T) {
	for _, tc := range []struct {
		name          string
		present, live bool
		want          *RestoreResult
	}{
		{name: "absent", live: true},
		{name: "stale boot", present: true},
		{name: "existing snapshot", present: true, live: true, want: new(NewRestoreResult(""))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var notified *RestoreResult
			p := NewIpythonKernelProvisioner(KernelProvisionerOptions{OnRestore: func(result *RestoreResult) { notified = result }})
			boot := &provisionerBoot{cancel: NewAbortSignal()}
			if tc.live {
				p.state.boot = boot
			}
			p.publishBootRestore(boot, tc.present, nil)
			if got := p.LastRestore(); !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(notified, tc.want) {
				t.Fatalf("restore=%#v, notice=%#v, want %#v", got, notified, tc.want)
			}
		})
	}
}

func TestProvisionerDisposeDuringSuccessfulBootUsesDisposeSnapshotPolicy(t *testing.T) {
	boot := &provisionerBoot{generation: 7, cancel: AbortedSignal()}
	manager := &ReplKernelManager{}
	state := provisionerState{boot: boot, generation: 7, disposed: true, disposeSnapshot: false}

	settlement := state.settleBootPublication(boot, manager, nil)
	if settlement.shutdownManager != manager || settlement.killManager != nil || settlement.snapshot {
		t.Fatalf("unexpected dispose settlement: %+v", settlement)
	}
	if settlement.err == nil || !strings.Contains(settlement.err.Error(), "disposed during startup") {
		t.Fatalf("expected disposed-startup error, got %v", settlement.err)
	}
}

func TestProvisionerKillDuringSuccessfulBootKillsUnpublishedKernel(t *testing.T) {
	boot := &provisionerBoot{generation: 7}
	manager := &ReplKernelManager{}
	state := provisionerState{generation: 8, disposed: true, disposeSnapshot: true}

	settlement := state.settleBootPublication(boot, manager, nil)
	if settlement.killManager != manager || settlement.shutdownManager != nil {
		t.Fatalf("unexpected killed settlement: %+v", settlement)
	}
	if settlement.err == nil || !strings.Contains(settlement.err.Error(), "killed during startup") {
		t.Fatalf("expected killed-startup error, got %v", settlement.err)
	}
}

func TestProvisionerFailedBootSnapshotHonorsGenerationBeforeDisposePolicy(t *testing.T) {
	boot := &provisionerBoot{generation: 9, cancel: AbortedSignal()}
	armed := provisionerState{boot: boot, generation: 9, disposed: true, disposeSnapshot: true}
	if snapshot := armed.failedBootSnapshot(boot); !snapshot {
		t.Fatal("expected the armed boot to use the dispose snapshot policy")
	}
	killed := provisionerState{generation: 10, disposed: true, disposeSnapshot: true}
	if snapshot := killed.failedBootSnapshot(boot); snapshot {
		t.Fatal("a killed boot must not overwrite the snapshot after dispose")
	}
}

func TestProvisionerManagerIsHiddenDuringStartupOrStop(t *testing.T) {
	manager := &ReplKernelManager{}
	p := &IpythonKernelProvisioner{state: &provisionerState{manager: manager, boot: &provisionerBoot{}}}
	if got := p.Manager(); got != nil {
		t.Fatal("manager should not be visible while a boot is active")
	}
	p.state.boot = nil
	p.state.stopGate = make(chan struct{})
	if got := p.Manager(); got != nil {
		t.Fatal("manager should not be visible while a stop gate is active")
	}
}

func TestEnsureKeepsBootAliveWhenWaiterCancelsBehindStopGate(t *testing.T) {
	p := NewIpythonKernelProvisioner(KernelProvisionerOptions{})
	signal := NewAbortSignal()
	gate := make(chan struct{})
	p.state.mu.Lock()
	p.state.stopGate = gate
	p.state.mu.Unlock()
	gateClosed := false
	defer func() {
		signal.Abort()
		p.state.mu.Lock()
		if boot := p.state.boot; boot != nil {
			boot.cancel.Abort()
		}
		p.state.mu.Unlock()
		if !gateClosed {
			close(gate)
		}
	}()
	waiting := make(chan struct{}, 1)
	result := make(chan error, 1)
	go func() {
		_, err := p.Ensure(func(message string) {
			if message == "Waiting for the previous kernel to stop..." {
				waiting <- struct{}{}
			}
		}, signal)
		result <- err
	}()
	select {
	case <-waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("boot did not wait for the active stop gate")
	}
	signal.Abort()
	if err := <-result; err == nil || !strings.Contains(err.Error(), "Python execution aborted") {
		t.Fatalf("Ensure() error = %v, want canceled waiter", err)
	}
	p.state.mu.Lock()
	boot := p.state.boot
	p.state.mu.Unlock()
	if boot == nil || boot.gate != gate {
		t.Fatal("the canceled waiter must leave its shared boot armed behind the stop gate")
	}
	boot.cancel.Abort()
	close(gate)
	gateClosed = true
	<-boot.done
}
