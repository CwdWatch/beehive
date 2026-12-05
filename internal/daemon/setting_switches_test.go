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

func TestSetServiceTierRejectsInvalidTier(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	response := w.HandleSetServiceTier(json.RawMessage(`{"serviceTier":"bogus"}`))
	if response.Success {
		t.Fatal("accepted invalid service tier")
	}
}
