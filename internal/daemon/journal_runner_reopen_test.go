package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

type recoverySettledEngine struct {
	*ScriptedEngine
	emitted chan struct{}
	release chan struct{}
}

func (e *recoverySettledEngine) RunPrompt(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool) error {
	payload, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "user", "content": request.Message, "timestamp": 1}})
	emit(EngineEvent{Type: "user_message", Payload: payload})
	close(e.emitted)
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	return nil
}

func TestJoinedRunnerRecoveryReopensSettledTurnAndPendingQueue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recovery.jsonl")
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &recoverySettledEngine{ScriptedEngine: base, emitted: make(chan struct{}), release: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path, AgentDir: dir}, engine)
	w.Core.Store = store
	setCreatedForTest(w)
	w.recoveryMu.Lock()
	_, err = w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	done := make(chan TurnSettle, 1)
	if err := w.Enqueue(LaneFollowUp, QueuedItem{Message: "settled user", Policy: TurnDirect, Done: done}); err != nil {
		t.Fatal(err)
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "follow_up_queued"})
	select {
	case <-engine.emitted:
	case <-ctx.Done():
		t.Fatal("turn did not emit")
	}
	w.lockCore()
	w.Core.QueuedInputSuspended = true
	w.Core.setQueue(LaneFollowUp, append(w.Core.followUpItems(), QueuedItem{Message: "pending user", Policy: TurnDirect, Priority: PriorityHuman}))
	w.unlockCore()
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "follow_up_queued"})
	close(engine.release)
	select {
	case turn := <-done:
		if turn.Kind != TurnCompleted || turn.acceptedRows != 1 {
			t.Fatalf("settle: %+v", turn)
		}
	case <-ctx.Done():
		t.Fatal("turn did not settle")
	}
	w.Stop()
	if err := w.RecordShutdownRecovery(); err != nil {
		t.Fatal(err)
	}
	if err := w.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSessionFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, raw := range reopened.Messages() {
		var m struct{ Role, Content string }
		if json.Unmarshal(raw, &m) == nil && m.Role == "user" && m.Content == "settled user" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("reopened user turn count = %d, messages = %s", count, reopened.Messages())
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	steering, follow, suspended, err := restoreQueueSnapshot(journal, "active")
	if err != nil || !suspended || len(steering) != 0 || len(follow) != 1 || follow[0].Message != "pending user" || follow[0].Priority != PriorityHuman || follow[0].Policy != TurnDirect {
		t.Fatalf("reopened queue: steering=%+v follow=%+v suspended=%v err=%v", steering, follow, suspended, err)
	}
}

// A daemon crash during a turn used to replay that turn's prompt, which the transcript already
// held, so the recipient saw the same message twice after the restart.
func TestCrashMidTurnResumesWithoutReplayingConsumedPrompt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recovery.jsonl")
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &recoverySettledEngine{ScriptedEngine: base, emitted: make(chan struct{}), release: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path, AgentDir: dir}, engine)
	w.Core.Store = store
	setCreatedForTest(w)
	w.recoveryMu.Lock()
	_, err = w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	if err := w.Enqueue(LaneFollowUp, QueuedItem{Message: "consumed prompt", Policy: TurnDirect}); err != nil {
		t.Fatal(err)
	}
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "follow_up_queued"})
	select {
	case <-engine.emitted:
	case <-ctx.Done():
		t.Fatal("turn did not start")
	}
	// Crash: read the queue the next daemon would restore, with the turn still running.
	steering, follow, _, err := restoreQueueSnapshot(w.recoveryJournal, "active")
	if err != nil {
		t.Fatal(err)
	}
	var messages []string
	for _, item := range append(steering, follow...) {
		messages = append(messages, item.Message)
	}
	if len(messages) != 1 || messages[0] != restartContinuationPrompt {
		t.Fatalf("recovered queue = %q, want only the restart continuation prompt", messages)
	}
	close(engine.release)
}

func TestShutdownRecoveryCapturesOnSessionLoop(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery.jsonl")}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoop(loopCtx, w.Core)
	w.sessionMu.Lock()
	w.sessionLoop, w.sessionCancel = loop, stopLoop
	w.sessionMu.Unlock()
	_, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	started, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { held <- loop.Do(ctx, func(*SessionCore) error { close(started); <-release; return nil }) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("loop command did not start")
	}
	done := make(chan error, 1)
	go func() { done <- w.RecordShutdownRecovery() }()
	var early bool
	var err error
	select {
	case err = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(release)
	if heldErr := <-held; heldErr != nil {
		t.Fatal(heldErr)
	}
	if !early {
		select {
		case err = <-done:
		case <-ctx.Done():
			t.Fatal("recovery snapshot did not complete")
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatal("shutdown recovery captured core outside the session loop")
	}
}
