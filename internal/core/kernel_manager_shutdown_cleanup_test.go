package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
)

func TestKernelShutdownConcurrentCleanupInterruptsWait(t *testing.T) {
	for _, phase := range []string{"acknowledgement", "exit"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				i := NewInner(KernelManagerOptions{})
				i.guarded.lifecycle.transition(lifecycleRunningValue())
				exit := make(chan struct{})
				i.child = &ChildHandle{exit: exit}
				acknowledgement := make(chan chan struct{}, 1)
				i.writeProtocolFrame = func(json.RawMessage) error {
					i.guardedMu.Lock()
					for _, done := range i.guarded.pendingDoneWaiters {
						acknowledgement <- done
					}
					i.guardedMu.Unlock()
					return nil
				}
				result := make(chan bool, 1)
				go func() { result <- i.performShutdown(KernelShutdownOptions{}) }()
				done := <-acknowledgement
				synctest.Wait()
				if phase == "exit" {
					i.guardedMu.Lock()
					for id, waiter := range i.guarded.pendingDoneWaiters {
						if waiter == done {
							delete(i.guarded.pendingDoneWaiters, id)
						}
					}
					i.guardedMu.Unlock()
					close(done)
					synctest.Wait()
				}
				i.cleanupResources(SignalTerm)
				synctest.Wait()
				select {
				case performed := <-result:
					if performed {
						t.Error("shutdown reported success after concurrent cleanup")
					}
				default:
					t.Error("shutdown remained blocked after concurrent cleanup")
				}
				close(exit)
			})
		})
	}
}
