package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

func TestRPCSessionHandleLeaseBlocksReplacement(t *testing.T) {
	session := NewRPCSession(nil, nil, nil)
	_, release := session.HandleLease()
	if session.mu.TryLock() {
		session.mu.Unlock()
		t.Fatal("replacement lock acquired while a handle lease was held")
	}
	release()
	if !session.mu.TryLock() {
		t.Fatal("replacement lock remained blocked after releasing the handle lease")
	}
	session.mu.Unlock()
}

func TestRPCFailedReplacementKeepsLiveSessionLease(t *testing.T) {
	for _, samePath := range []bool{false, true} {
		root := t.TempDir()
		path := filepath.Join(root, "current.jsonl")
		target := filepath.Join(root, "replacement.jsonl")
		if samePath {
			target = path
		}
		lease, err := AcquireRuntimeSessionLease(path, root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(lease.Release)
		live := &RPCEngineHandle{Engine: &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{})}, Provisioner: core.NewIpythonKernelProvisioner(core.KernelProvisionerOptions{})}, SessionLease: lease}
		buildErr := errors.New("fixture build failed")
		session := NewRPCSession(live, func(_ context.Context, request RPCEngineRequest) (*RPCEngineHandle, error) {
			if request.ReuseLease != samePath {
				t.Errorf("reuse lease = %t, want %t", request.ReuseLease, samePath)
			}
			return nil, buildErr
		}, nil)
		if err := session.ReplaceLocked(t.Context(), RPCEngineRequest{Kind: "open", SessionPath: target}); !errors.Is(err, buildErr) {
			t.Fatalf("replace = %v, want factory failure", err)
		}
		handle, release := session.HandleLease()
		retained := handle == live && handle.SessionLease == lease
		release()
		if !retained || LiveLeaseOwnerFor(root, path) == nil {
			t.Fatal("failed replacement did not retain the live lease")
		}
		if err := session.Dispose(t.Context()); err != nil {
			t.Fatal(err)
		}
		if LiveLeaseOwnerFor(root, path) != nil {
			t.Fatal("disposing the unchanged session did not release its lease")
		}
	}
}

func TestRPCCanceledSamePathReplacementDisposesProvisionalKernel(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "current.jsonl")
	lease, err := AcquireRuntimeSessionLease(path, root)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	live := &RPCEngineHandle{Engine: &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{})}, Provisioner: core.NewIpythonKernelProvisioner(core.KernelProvisionerOptions{})}, SessionLease: lease}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	done := make(chan error, 1)
	session := NewRPCSession(live, func(_ context.Context, request RPCEngineRequest) (*RPCEngineHandle, error) {
		if request.ReadyGate == nil || !request.ReuseLease {
			t.Fatal("same-path gate and lease reuse missing")
		}
		gate := core.KernelReadyGate(func() <-chan struct{} { close(started); return (*request.ReadyGate)() })
		provisioner := core.NewIpythonKernelProvisioner(core.KernelProvisionerOptions{KernelReadyGate: &gate})
		go func() { _, err := provisioner.Ensure(nil, nil); done <- err }()
		<-started
		cancel()
		return &RPCEngineHandle{Engine: &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{})}, Provisioner: provisioner}}, nil
	}, nil)
	if err := session.Replace(ctx, RPCEngineRequest{Kind: "open", SessionPath: path}); !errors.Is(err, context.Canceled) {
		t.Fatalf("replace = %v, want cancellation", err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("provisional kernel unexpectedly started")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("provisional kernel remained blocked on readiness gate")
	}
	if session.Handle() != live || live.SessionLease != lease || LiveLeaseOwnerFor(root, path) == nil {
		t.Fatal("canceled replacement lost live handle or lease")
	}
	if err := session.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRPCSessionReleasesLeasesWhenHandlesRetire(t *testing.T) {
	root := t.TempDir()
	oldPath := filepath.Join(root, "old.jsonl")
	nextPath := filepath.Join(root, "next.jsonl")
	oldLease, err := AcquireRuntimeSessionLease(oldPath, root)
	if err != nil {
		t.Fatal(err)
	}
	defer oldLease.Release()
	nextLease, err := AcquireRuntimeSessionLease(nextPath, root)
	if err != nil {
		t.Fatal(err)
	}
	defer nextLease.Release()

	oldHandle := &RPCEngineHandle{SessionLease: oldLease}
	releaseRPCEngineSessionLease(oldHandle)
	if LiveLeaseOwnerFor(root, oldPath) != nil {
		t.Fatal("replaced handle retained its session lease")
	}
	if LiveLeaseOwnerFor(root, nextPath) == nil {
		t.Fatal("replacement handle lost its session lease")
	}

	session := NewRPCSession(&RPCEngineHandle{SessionLease: nextLease}, nil, nil)
	if err := session.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
	if LiveLeaseOwnerFor(root, nextPath) != nil {
		t.Fatal("disposed handle retained its session lease")
	}
}

func TestRPCSessionBuffersConnectionEventsUntilPromptResponseFlush(t *testing.T) {
	var output bytes.Buffer
	writer := NewLineWriter(&output)
	defer writer.Close()
	session := NewRPCSession(nil, nil, writer)

	session.SetPromptResponsePending(true)
	session.WriteConnectionOutput(map[string]any{"sequence": 1})
	session.WriteConnectionOutput(map[string]any{"sequence": 2})
	writer.Drain()
	if output.Len() != 0 {
		t.Fatalf("buffered events reached the writer before the prompt response flush: %q", output.String())
	}

	session.FlushConnectionEvents()
	writer.Drain()
	writer.Close()

	lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("got %d flushed frames, want 2: %q", len(lines), output.String())
	}
	var first, second map[string]any
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(lines[1], &second); err != nil {
		t.Fatal(err)
	}
	if first["sequence"] != float64(1) || second["sequence"] != float64(2) {
		t.Fatalf("flush changed event order: %v then %v", first, second)
	}
}
