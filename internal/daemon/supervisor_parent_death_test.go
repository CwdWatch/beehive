package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestChildNamesParentUsesFlattenedRuntimeMetadata(t *testing.T) {
	command := json.RawMessage(`{"sessionPath":"/tmp/child.jsonl","runtimeMetadata":{"kind":"subagent","parentActiveSessionId":"p-1","rlmDepth":1}}`)
	if !ChildNamesParent(command, "p-1") {
		t.Fatal("expected matching child")
	}
	if ChildNamesParent(command, "p-2") {
		t.Fatal("different parent must not match")
	}
	if ChildNamesParent(json.RawMessage(`{"sessionPath":"/tmp/root.jsonl"}`), "p-1") {
		t.Fatal("top-level create must not match")
	}
}

type deadChildTest struct {
	killed, marked bool
	persistErr     error
	log            string
}

func (c *deadChildTest) WorkerID() string { return "child-1" }
func (c *deadChildTest) KillForParentDeath(context.Context) (bool, error) {
	c.killed = true
	return true, nil
}
func (c *deadChildTest) MarkStopRequested()            { c.marked = true }
func (c *deadChildTest) PersistStop() error            { return c.persistErr }
func (c *deadChildTest) LogParentDeath(message string) { c.log = message }

func TestCloseDeadChildKillOwnsCleanupWhenStopPersistFails(t *testing.T) {
	child := &deadChildTest{persistErr: errors.New("disk failure")}
	if !closeDeadChild(context.Background(), child) {
		t.Fatal("routed kill should own child exit")
	}
	if !child.killed || !child.marked || child.log == "" {
		t.Fatalf("stop handling incomplete: %+v", child)
	}
}
func TestCloseDeadChildRefusalRemainsForRetry(t *testing.T) {
	child := &refusingChildTest{}
	if closeDeadChild(context.Background(), child) {
		t.Fatal("refused close must remain pending")
	}
}

type refusingChildTest struct{}

func (*refusingChildTest) WorkerID() string                                 { return "child-2" }
func (*refusingChildTest) KillForParentDeath(context.Context) (bool, error) { return false, nil }
func (*refusingChildTest) MarkStopRequested()                               {}
func (*refusingChildTest) PersistStop() error                               { return nil }
func (*refusingChildTest) LogParentDeath(string)                            {}
