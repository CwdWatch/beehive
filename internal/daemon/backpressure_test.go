package daemon

import (
	"encoding/json"
	"testing"
)

func TestWorkerOverloadedResponseIsTypedAndNamesWorker(t *testing.T) {
	var response map[string]any
	if err := json.Unmarshal(workerOverloadedResponse("get_state", "w-busy").Typed, &response); err != nil {
		t.Fatal(err)
	}
	data, _ := response["data"].(map[string]any)
	if response["type"] != "get_state" || response["success"] != false || response["error"] != "Session worker w-busy is overloaded; retry later" || data["code"] != "worker_overloaded" {
		t.Fatalf("response=%#v", response)
	}
}
