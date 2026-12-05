package daemon

import "testing"

func TestWorkerOverloadedResponseIsTypedAndNamesWorker(t *testing.T) {
	response := workerOverloadedResponse("get_state", "w-busy").Typed
	if response == nil {
		t.Fatal("overload response is missing")
	}
	data, _ := response.Data.(map[string]any)
	if response.Type != "get_state" || response.Success || response.Error == nil || *response.Error != "Session worker w-busy is overloaded; retry later" || data["code"] != "worker_overloaded" {
		t.Fatalf("response=%#v", response)
	}
}
