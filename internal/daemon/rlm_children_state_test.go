package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestRunStateVerdictCancelAndSettle(t *testing.T) {
	s := RunningRunState()
	if !s.Apply(RunEvent{Kind: "cancel", Reason: ptrString("stop")}) {
		t.Fatal("cancel not applied")
	}
	if s.Status() != "cancelled" || !s.Apply(RunEvent{Kind: "cancel_refused"}) || !s.IsRunning() {
		t.Fatal("refused cancel must restore running")
	}
	if !s.Apply(RunEvent{Kind: "idle_read"}) || s.Status() != "done" || !s.Apply(RunEvent{Kind: "funnel"}) || !s.FunnelFired() {
		t.Fatal("idle verdict must settle")
	}
	if s.Apply(RunEvent{Kind: "failed"}) {
		t.Fatal("settled state changed")
	}
}
func TestGoalContinuationWaitsForChildSettleAndNoReplyNotice(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state RunState
		flags rlmChildRecordExtra
		want  bool
	}{
		{name: "running already replied", state: RunningRunState(), flags: rlmChildRecordExtra{repliedSinceTask: true}, want: true},
		{name: "failed before settlement", state: RunState{phase: phaseVerdict, result: RunVerdict{Kind: "error"}}, want: true},
		{name: "settled with notice pending", state: ReseededRunState(RunVerdict{Kind: "done"}), flags: rlmChildRecordExtra{promptAdmitted: true}, want: true},
		{name: "settled notice sent", state: ReseededRunState(RunVerdict{Kind: "done"}), flags: rlmChildRecordExtra{promptAdmitted: true, noticeDelivered: true}},
		{name: "settled reply sent", state: ReseededRunState(RunVerdict{Kind: "done"}), flags: rlmChildRecordExtra{promptAdmitted: true, repliedSinceTask: true}},
		{name: "settled factory child", state: ReseededRunState(RunVerdict{Kind: "done"}), flags: rlmChildRecordExtra{promptAdmitted: true, factory: true}},
		{name: "settled error", state: ReseededRunState(RunVerdict{Kind: "error"}), flags: rlmChildRecordExtra{promptAdmitted: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			children := NewSupervisorChildSessions(nil, "", "", "")
			children.Register(ChildRecord{ChildID: "child", State: tc.state, rlmChildRecordExtra: tc.flags})
			if got := children.AnyAwaitingReply(); got != tc.want {
				t.Errorf("awaiting child reply = %v, want %v", got, tc.want)
			}
			engine := &AgentSessionEngine{children: children}
			if got := engine.refreshGoalContinuationWork().WorkUnsettled; got != tc.want {
				t.Errorf("goal waits for child = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEngineMarksTheActiveChildReplyInGoalProbe(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{
		ChildID: "child", ActiveSessionID: "active", State: ReseededRunState(RunVerdict{Kind: "done"}),
		rlmChildRecordExtra: rlmChildRecordExtra{promptAdmitted: true},
	})
	engine := &AgentSessionEngine{children: children}
	engine.MarkChildReply("unrelated")
	if !engine.refreshGoalContinuationWork().WorkUnsettled {
		t.Fatal("an unrelated sender released the child gate")
	}
	engine.MarkChildReply("active")
	if engine.refreshGoalContinuationWork().WorkUnsettled {
		t.Fatal("the tracked child's reply did not release the child gate")
	}
}

func TestRetirementClaimsFinishStepsOnce(t *testing.T) {
	r := LiveRetirement()
	if !r.Apply(RetirementEvent{Kind: "begin_delete"}) || !r.Retiring() {
		t.Fatal("delete should retire")
	}
	if !r.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "delete", WasRunning: true}}) {
		t.Fatal("kill confirmation failed")
	}
	if !r.Apply(RetirementEvent{Kind: "claim", Step: FinishNotified}) || r.Apply(RetirementEvent{Kind: "claim", Step: FinishNotified}) {
		t.Fatal("finish step must advance once")
	}
}
func TestSupervisorChildNotifications(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	var deleted string
	var updated string
	children.SetDeleteNotifier(func(id string) { deleted = id })
	children.SetChildUpdateSink(func(record ChildRecord) { updated = record.ChildID })
	children.Register(ChildRecord{ChildID: "sub-a", ActiveSessionID: "active-a"})
	if updated != "sub-a" {
		t.Fatalf("update child = %q", updated)
	}
	if !children.Remove("sub-a") || deleted != "sub-a" {
		t.Fatalf("delete notification = %q", deleted)
	}
}

func TestFinishRetirementDeletesOnce(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{
		ChildID:         "sub-a",
		ActiveSessionID: "active-a",
		SessionName:     "worker",
		StartedAtMS:     1,
		State:           ReseededRunState(RunVerdict{Kind: "done"}),
	})
	record := children.Find("sub-a")
	if !record.Retirement.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "delete"}}) {
		t.Fatal("delete confirmation failed")
	}
	updates := 0
	finalStatus := ""
	children.SetChildUpdateSink(func(row ChildRecord) {
		updates++
		finalStatus = row.State.Status()
	})
	deletes := 0
	children.SetDeleteNotifier(func(string) { deletes++ })
	settled := make(chan struct{}, 1)
	children.SetSettleHook(func() { settled <- struct{}{} })
	record.renameLock.Lock()
	children.finishRetirement(record)
	children.finishRetirement(record)
	record.renameLock.Unlock()
	if children.Find("sub-a") != nil || updates != 1 || finalStatus != "cancelled" || deletes != 1 {
		t.Fatalf("finish result: child=%v updates=%d status=%q deletes=%d", children.Find("sub-a"), updates, finalStatus, deletes)
	}
	deleted, ok := children.DeletedChild("sub-a")
	if !ok || deleted.status != "done" {
		t.Fatalf("deleted receipt = %#v, %v", deleted, ok)
	}
	select {
	case <-settled:
	case <-time.After(time.Second):
		t.Fatal("delete settle hook did not run")
	}
}

func ptrString(s string) *string { return &s }

func TestFindMatchesSelectorsInCreationOrder(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{ChildID: "first", SessionName: "worker"})
	children.Register(ChildRecord{ChildID: "worker", SessionName: "other"})
	if record := children.Find("worker"); record == nil || record.ChildID != "worker" {
		t.Fatalf("find by exact child ID = %#v", record)
	}
	if record := children.findRecord("worker"); record == nil || record.ChildID != "first" {
		t.Fatalf("find_record by session name = %#v", record)
	}
	if _, err := children.resolveChild("worker", "child"); err == nil || err.Error() != `RLM child selector "worker" is ambiguous in the current parent session` {
		t.Fatalf("ambiguous child selector error = %v", err)
	}
}

func TestElapsedMSClampsFutureStart(t *testing.T) {
	if got := elapsedMS(42, 50); got != 0 {
		t.Fatalf("future start elapsed = %d", got)
	}
	if got := elapsedMS(50, 42); got != 8 {
		t.Fatalf("elapsed = %d", got)
	}
}

func TestReseedFromLedgerRestoresLiveChildMetadata(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	sessionsDir := filepath.Join(root, "sessions")
	parentFile := filepath.Join(sessionsDir, "parent.jsonl")
	otherParent := filepath.Join(sessionsDir, "other-parent.jsonl")
	childDir := filepath.Join(sessionsDir, "child")
	childFile := filepath.Join(childDir, "session.jsonl")
	legacyDir := filepath.Join(sessionsDir, "legacy-child")
	legacyFile := filepath.Join(legacyDir, "legacy.jsonl")
	otherChild := filepath.Join(sessionsDir, "other-child.jsonl")
	deletedChild := filepath.Join(sessionsDir, "deleted-child.jsonl")
	for _, path := range []string{parentFile, otherParent, childFile, legacyFile, otherChild, deletedChild} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	transcripts, err := core.TranscriptsForHome(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{parentFile, otherParent, childFile, legacyFile, otherChild, deletedChild} {
		id := core.SessionIDFromRef(path)
		header, err := json.Marshal(map[string]string{"type": "session", "id": id})
		if err != nil {
			t.Fatal(err)
		}
		if err := transcripts.Create(context.Background(), id, string(header)); err != nil {
			t.Fatal(err)
		}
	}
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	factory := &RlmFactoryTag{SpecID: "spec", RunID: "run"}
	for _, input := range []RlmSpawnInput{
		{ChildID: "factory-child", Parent: parentFile, Child: childFile, Depth: 1, Name: "worker", Factory: factory},
		{ChildID: "legacy-child", Parent: parentFile, Child: legacyFile, Depth: 1, Name: "legacy"},
		{ChildID: "other-child", Parent: otherParent, Child: otherChild, Depth: 1, Name: "other"},
		{ChildID: "deleted-child", Parent: parentFile, Child: deletedChild, Depth: 1, Name: "deleted"},
	} {
		if err := ledger.AppendSpawn(input); err != nil {
			t.Fatal(err)
		}
	}
	if err := ledger.AppendDelete("deleted-child", deletedChild, RlmLedgerDeleteUser); err != nil {
		t.Fatal(err)
	}
	prompt := "run the child task"
	if _, err := WriteRLMSubagentDisplay(agentDir, RLMSubagentDisplayEntry{
		Type: "rlm_subagent", ChildID: "factory-child", SessionName: "display-name",
		SessionDir: childDir, SessionFile: childFile, Prompt: &prompt,
		Model:  json.RawMessage(`{"provider":"provider","modelId":"model"}`),
		Status: "running", CreatedAt: 123,
	}); err != nil {
		t.Fatal(err)
	}
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.SetIdentity(ParentIdentity{SessionFile: &parentFile})
	if err := children.ReseedFromLedger(ledger); err != nil {
		t.Fatal(err)
	}
	record := children.Find("factory-child")
	if record == nil || len(children.List()) != 2 {
		t.Fatalf("reseeded children = %#v", children.List())
	}
	if record.ActiveSessionID != "session" || record.SessionID == nil || *record.SessionID != "session" || record.SessionFile == nil || *record.SessionFile != childFile || record.SessionName != "worker" || record.SessionDir != childDir {
		t.Fatalf("reseeded identity = %#v", record)
	}
	if record.Model != "provider/model" || record.Label != RLMChildLabel(prompt) || record.StartedAtMS != 123 || record.State.Status() != "error" {
		t.Fatalf("reseeded display = %#v", record)
	}
	if !record.factory || !record.promptAdmitted || !record.noticeDelivered {
		t.Fatalf("reseeded flags: factory=%v admitted=%v notice=%v", record.factory, record.promptAdmitted, record.noticeDelivered)
	}
	legacy := children.Find("legacy-child")
	if legacy == nil || legacy.StartedAtMS != fileCreationTimeMS(legacyFile) || legacy.State.Status() != "done" {
		t.Fatalf("legacy child metadata = %#v", legacy)
	}
	if children.Find("other-child") != nil || children.Find("deleted-child") != nil {
		t.Fatal("reseed included a different-parent or deleted child")
	}
	if records, err := ledgerChildRecords(NewRLMChildLedger(agentDir, ""), parentFile); err != nil || len(records) != 0 {
		t.Fatalf("reseed without a configured sessions directory = %#v, %v", records, err)
	}
}
