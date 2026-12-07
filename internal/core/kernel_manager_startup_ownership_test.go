package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

func TestKernelShutdownWaitsForExitAfterAcknowledgement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		exit := make(chan struct{})
		i.child = &ChildHandle{exit: exit}
		i.writeProtocolFrame = func(json.RawMessage) error {
			i.guardedMu.Lock()
			defer i.guardedMu.Unlock()
			for id, done := range i.guarded.pendingDoneWaiters {
				delete(i.guarded.pendingDoneWaiters, id)
				close(done)
			}
			return nil
		}
		result := make(chan bool, 1)
		go func() { result <- i.performShutdown(KernelShutdownOptions{}) }()
		synctest.Wait()
		early := len(result) != 0
		close(exit)
		synctest.Wait()
		if early || len(result) == 0 || !<-result {
			t.Fatal("shutdown did not wait for kernel exit after acknowledgement")
		}
	})
}

func TestKernelShutdownTimesOutWhileWritingShutdownFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		i.child = &ChildHandle{exit: make(chan struct{})}
		entered, release := make(chan struct{}), make(chan struct{})
		i.writeProtocolFrame = func(json.RawMessage) error {
			close(entered)
			<-release
			return errors.New("stdin closed")
		}
		result := make(chan bool, 1)
		go func() { result <- i.performShutdown(KernelShutdownOptions{}) }()
		<-entered
		time.Sleep(time.Duration(kernelShutdownTimeoutMS) * time.Millisecond)
		synctest.Wait()
		completed := len(result) != 0
		close(release)
		if !<-result || !completed || i.child != nil {
			t.Fatal("shutdown did not clean up before the stdin write was released")
		}
	})
}

func TestProvisionerDisposalWaitsForBootstrapOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell fixture for uv")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "uv"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("BEEHIVE_KERNEL_VENV", filepath.Join(dir, "venv"))
	t.Setenv("BEEHIVE_KERNEL_PYTHON", "")
	// The process-wide semaphore must not belong to this test's bubble.
	acquireKernelBootPermit(nil)
	releaseKernelBootPermit()
	synctest.Test(t, func(t *testing.T) {
		p := NewIpythonKernelProvisioner(KernelProvisionerOptions{CWD: t.TempDir()})
		entered, release := make(chan struct{}), make(chan struct{})
		go func() {
			_, _ = p.Ensure(func(progress string) {
				if progress == "› setting up python kernel (one-time, ~30s)…" {
					close(entered)
					<-release
				}
			}, nil)
		}()
		synctest.Wait()
		select {
		case <-entered:
		default:
			close(release)
			t.Fatal("bootstrap never entered the fixture")
		}
		disposed := make(chan struct{})
		go func() { p.Dispose(nil); close(disposed) }()
		synctest.Wait()
		select {
		case <-disposed:
			t.Error("disposal returned while startup still owned bootstrap work")
		default:
		}
		close(release)
		<-disposed
	})
}

func TestProtocolRepairStartsReplacementThroughReadyHandshake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell fixture as the kernel executable")
	}
	t.Setenv(OrphanProcessJournalEnv, filepath.Join(t.TempDir(), "orphan-journal.jsonl"))
	python := filepath.Join(t.TempDir(), "kernel")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' '{\"event\":\"ready\",\"protocol\":%d}'\nwhile read -r line; do :; done\n", REPLProtocolVersion)
	if err := os.WriteFile(python, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	manager := NewReplKernelManager(KernelManagerOptions{Python: &python})
	t.Cleanup(manager.Kill)
	i := manager.inner
	owner := &RepairOwner{}
	i.guarded.lifecycle.transition(lifecycleRunningValue())
	i.guarded.protocolRepair = &RepairHandle{Owner: owner, Slot: NewMemoSlot()}
	i.repairProtocolChild(i.currentGeneration(), owner)
	if !manager.IsRunning() || manager.processID() == nil {
		t.Fatal("protocol repair did not bring the replacement kernel online")
	}
}

func TestRetiredSpawnFailureDoesNotInvalidateReplacementStart(t *testing.T) {
	manager := NewReplKernelManager(KernelManagerOptions{})
	i := manager.inner
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	oldGeneration := i.currentGeneration()
	manager.Kill()
	replacement := NewMemoSlot()
	i.guarded.lifecycle.transition(lifecycleStartingWith(replacement))
	generation := i.currentGeneration()
	i.recordKernelSpawnFailure(oldGeneration, errors.New("old executable did not start"))
	if i.currentGeneration() != generation || i.guarded.lifecycle.startingMut() == nil || i.guarded.lifecycle.startingMut().start != replacement {
		t.Fatal("old spawn failure invalidated the replacement start")
	}
}

func TestShutdownPreventsLateKernelChildPublication(t *testing.T) {
	manager := NewReplKernelManager(KernelManagerOptions{})
	inner := manager.inner
	inner.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	child := &ChildHandle{generation: inner.currentGeneration()}
	manager.Kill()
	if ready := inner.publishStartingChild(child); ready != nil || manager.processID() != nil {
		t.Fatal("shutdown did not fence a late child from the old startup generation")
	}
}

func TestKernelCleanupDoesNotSignalReusedPID(t *testing.T) {
	t.Setenv(OrphanProcessJournalEnv, "")
	reaped := exec.Command("/bin/true")
	if err := reaped.Run(); err != nil {
		t.Fatal(err)
	}
	other := exec.Command("/bin/cat")
	stdin, err := other.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()

	// Model PID reuse without waiting for the operating system to recycle a PID.
	i := NewInner(KernelManagerOptions{})
	i.child = &ChildHandle{cmd: reaped, pid: other.Process.Pid}
	i.cleanupResources(SignalKill)
	_ = stdin.Close()
	if err := other.Wait(); err != nil {
		t.Fatalf("cleanup signaled a process that did not belong to the kernel: %v", err)
	}
}
