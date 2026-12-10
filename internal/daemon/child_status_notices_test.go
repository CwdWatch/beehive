package daemon

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestAuthorizedChildStatusRoutesToDurableInbox(t *testing.T) {
	dir := t.TempDir()
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}}
	w := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	setCreatedForTest(w)
	w.Core.QueuedInputSuspended = true
	inbox := core.OpenSessionInbox(dir)
	engine.SetInbox(inbox)
	custom := map[string]any{"role": "custom", "customType": RLMChildTerminalNoticeCustomType, "content": "Child finished", "display": true, "details": map[string]any{"sessionName": "fixture-child"}}
	payload, err := json.Marshal(map[string]any{"customMessage": custom, "rlmNoticeNonce": MintChildStatusNoticeCapability()})
	if err != nil {
		t.Fatal(err)
	}
	if reply := w.HandleQueue(payload, LaneFollowUp); !reply.Success {
		t.Fatal(responseError(reply))
	}
	if reply := w.HandleQueue(payload, LaneFollowUp); reply.Success {
		t.Fatal("reused capability admitted")
	}
	if w.Core.QueuedInputSuspended {
		t.Fatal("accepted follow-up did not resume the queue")
	}
	waiting := core.OpenSessionInbox(dir).WaitingMessages()
	if len(waiting) != 1 || waiting[0].Class != core.InboxClassChildExited || waiting[0].Text != "Child finished" || waiting[0].Sender == nil || *waiting[0].Sender != "fixture-child" {
		t.Fatalf("reopened inbox = %+v", waiting)
	}
	if len(w.Core.followUpItems()) != 1 || w.Core.followUpItems()[0].QueueKey == nil || *w.Core.followUpItems()[0].QueueKey != "inbox:arrival" || len(w.Core.steeringItems()) != 0 {
		t.Fatalf("expected exactly one inbox wake on follow-up lane, got %+v / %+v", w.Core.followUpItems(), w.Core.steeringItems())
	}
}

func TestChildStatusNoticeCapabilityIsSingleUse(t *testing.T) {
	capability := MintChildStatusNoticeCapability()
	if !ConsumeChildStatusNoticeCapability(capability) || ConsumeChildStatusNoticeCapability(capability) {
		t.Fatal("capability must be consumed exactly once")
	}
	if ConsumeChildStatusNoticeCapability("") {
		t.Fatal("empty capability must not authenticate")
	}
}
func TestReservedChildStatusKindsAreExact(t *testing.T) {
	if !IsReservedChildStatusCustomType(map[string]any{"customType": RLMChildTerminalNoticeCustomType}) {
		t.Fatal("expected reserved kind")
	}
	if IsReservedChildStatusCustomType(map[string]any{"customType": RLMChildTerminalNoticeCustomType + "_v2"}) {
		t.Fatal("lookalike must not be reserved")
	}
}
