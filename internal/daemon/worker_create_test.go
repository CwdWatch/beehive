package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCreatePayloadRLMDepth(t *testing.T) {
	depth, max, err := CreatePayloadRLMDepth([]byte(`{"rlmDepth":2,"rlmMaxDepth":8}`))
	if err != nil || *depth != 2 || *max != 8 {
		t.Fatalf("got %v %v %v", depth, max, err)
	}
	if _, _, err = CreatePayloadRLMDepth([]byte(`{"rlmDepth":-1}`)); err == nil {
		t.Fatal("negative depth accepted")
	}
	if _, _, err = CreatePayloadRLMDepth([]byte(`{"rlmDepth":4294967296}`)); err == nil {
		t.Fatal("overflow depth accepted")
	}
}

func TestPrepareCreateRequestValidationAndRuntimeIdentity(t *testing.T) {
	req, err := PrepareCreateRequest([]byte(`{"cwd":"/work","sessionDir":"/sessions","thinking":"high","rlmDepth":2,"runtimeMetadata":{"kind":"subagent","rlmChildId":"sub-x","parentSessionId":"parent","factory":{}}}`), "/agent")
	if err != nil {
		t.Fatal(err)
	}
	if req.CWD != "/work" || req.SessionDir != "/sessions" || req.RLMChildID == nil || *req.RLMChildID != "sub-x" || req.ParentSessionID == nil || *req.ParentSessionID != "parent" || !req.FactoryChild || req.RLMDepth == nil || *req.RLMDepth != 2 {
		t.Fatalf("unexpected request: %+v", req)
	}
	for _, payload := range []string{`{"thinking":"bogus"}`, `{"thinking":4}`, `{"noSession":true,"sessionPath":"/tmp/session"}`, `{"rlmDepth":-1}`} {
		if _, err := PrepareCreateRequest([]byte(payload), "/agent"); err == nil {
			t.Errorf("accepted invalid payload %s", payload)
		}
	}
}

func TestWorkerServerCapabilitiesGateFactoryLane(t *testing.T) {
	dir := t.TempDir()
	enabled := workerServerCapabilities(dir)
	if slices.Contains(enabled, "factory_activity") {
		t.Fatal("factory lane enabled without opt-in")
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"factory":{"enabled":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	enabled = workerServerCapabilities(dir)
	if !slices.Contains(enabled, "factory_activity") {
		t.Fatal("factory lane missing when enabled")
	}
}

func TestFactoryActivityGraphFallbackWithoutKernel(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Created = true
	input, err := ParseFactoryActivityInput(json.RawMessage(`{"action":"graph","runId":false,"timeoutMs":"invalid"}`))
	if err != nil || input.RunID != nil || input.TimeoutMS != nil {
		t.Fatalf("optional wrong-typed fields should be ignored: input=%+v err=%v", input, err)
	}
	response := worker.HandleFactoryActivity(context.Background(), json.RawMessage(`{"action":"graph"}`))
	if !response.Success {
		t.Fatalf("kernel-less graph should succeed: %+v", response)
	}
	data, ok := response.Data.(map[string]any)
	if !ok || data["factorySpecs"] != 0 {
		t.Fatalf("unexpected graph fallback: %#v", response.Data)
	}
	if runs, ok := data["runs"].([]any); !ok || len(runs) != 0 {
		t.Fatalf("expected empty runs: %#v", data["runs"])
	}
}
