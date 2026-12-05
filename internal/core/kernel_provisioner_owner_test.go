package core

import (
	"strings"
	"testing"
)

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
