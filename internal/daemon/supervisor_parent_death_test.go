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
	killed, marked, stopped bool
	persistErr              error
	log                     string
}

func (c *deadChildTest) WorkerID() string { return "child-1" }
func (c *deadChildTest) KillForParentDeath(context.Context) (bool, error) {
	c.killed = true
	return true, nil
}
func (c *deadChildTest) MarkStopRequested()               { c.marked = true }
func (c *deadChildTest) StopWorker(context.Context) error { c.stopped = true; return c.persistErr }
func (c *deadChildTest) LogParentDeath(message string)    { c.log = message }

func TestCloseDeadChildKillOwnsCleanupWhenStopPersistFails(t *testing.T) {
	child := &deadChildTest{persistErr: errors.New("disk failure")}
	if !closeDeadChild(context.Background(), child) {
		t.Fatal("routed kill should own child exit")
	}
	if !child.killed || !child.marked || !child.stopped || child.log == "" {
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
func (*refusingChildTest) StopWorker(context.Context) error                 { return nil }
func (*refusingChildTest) LogParentDeath(string)                            {}

func TestSelectResidentChildrenUsesDirectParentLinkAndExcludesParent(t *testing.T) {
	parent := &deadChildTest{}
	child := &deadChildTest{}
	unrelated := &deadChildTest{}
	rows := []ResidentChildDescriptor{
		{WorkerID: "parent", CreateCommand: json.RawMessage(`{"runtimeMetadata":{"parentActiveSessionId":"p-1"}}`), Child: parent},
		{WorkerID: "child", CreateCommand: json.RawMessage(`{"runtimeMetadata":{"parentActiveSessionId":"p-1"}}`), Child: child},
		{WorkerID: "other", CreateCommand: json.RawMessage(`{"runtimeMetadata":{"parentActiveSessionId":"p-2"}}`), Child: unrelated},
		{WorkerID: "root", CreateCommand: json.RawMessage(`{"sessionPath":"/tmp/root.jsonl"}`), Child: &deadChildTest{}},
	}
	selected := SelectResidentChildren("parent", "p-1", rows)
	if len(selected) != 1 || selected[0] != child {
		t.Fatalf("selected direct children: %#v", selected)
	}
}
