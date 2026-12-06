package daemon

import (
	"context"
	"reflect"
	"testing"
)

type abortOrderEngine struct {
	*ScriptedEngine
	calls []string
}

func (e *abortOrderEngine) AbortCompaction() bool {
	e.calls = append(e.calls, "compaction")
	return true
}

func (e *abortOrderEngine) AbortInFlightTurn() {
	e.calls = append(e.calls, "turn")
}

func TestAbortCancelsCompactionBeforeTurn(t *testing.T) {
	for _, sendQueued := range []bool{false, true} {
		engine := &abortOrderEngine{ScriptedEngine: &ScriptedEngine{}}
		worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, engine)
		_, cancel := context.WithCancel(context.Background())
		worker.turnCancel = func() { engine.calls = append(engine.calls, "turn context"); cancel() }
		worker.requestAbort(sendQueued)
		if want := []string{"compaction", "turn context", "turn"}; !reflect.DeepEqual(engine.calls, want) {
			t.Fatalf("sendQueued=%v: calls = %v, want %v", sendQueued, engine.calls, want)
		}
	}
}
