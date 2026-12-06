package daemon

import (
	"encoding/json"
	"testing"
)

func TestSetScopedModelsRejectsNonArrays(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	for _, payload := range []string{`{"scopedModels":null}`, `{"scopedModels":{}}`, `{}`} {
		response := w.HandleSetScopedModels(json.RawMessage(payload))
		if response.Success {
			t.Fatalf("accepted %s", payload)
		}
	}
}

func TestSetScopedModelsRejectsNullThinkingLevel(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	response := w.HandleSetScopedModels(json.RawMessage(`{"scopedModels":[{"model":{"provider":"p","id":"m"},"thinkingLevel":null}]}`))
	if response.Success {
		t.Fatal("accepted null thinking level")
	}
}

func TestSetTransportAcceptsSerdeCachedWireName(t *testing.T) {
	w := NewWorker(WorkerConfig{AgentDir: t.TempDir(), ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	w.Core.CWD = t.TempDir()
	response := w.HandleSetTransport(json.RawMessage(`{"transport":"websocket_cached"}`))
	if !response.Success {
		t.Fatalf("set transport failed: %v", response.Error)
	}
}

func TestCycleModelOnUnsupportedEngineFails(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	response := w.HandleCycleModel(json.RawMessage(`{}`))
	if response.Success {
		t.Fatal("expected unsupported engine to reject model cycling")
	}
}

func TestCycleModelIndexUsesFirstCandidateWhenCurrentIsMissing(t *testing.T) {
	if got := cycleModelIndex(0, 3, "forward"); got != 1 {
		t.Fatalf("forward index = %d, want 1", got)
	}
	if got := cycleModelIndex(0, 3, "backward"); got != 2 {
		t.Fatalf("backward index = %d, want 2", got)
	}
}

func TestSetServiceTierRejectsInvalidTier(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	response := w.HandleSetServiceTier(json.RawMessage(`{"serviceTier":"bogus"}`))
	if response.Success {
		t.Fatal("accepted invalid service tier")
	}
}
