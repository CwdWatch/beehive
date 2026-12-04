package daemon

import "testing"

func TestAcpCancelledResponse(t *testing.T) {
	got := AcpCancelledResponse(7)
	result := got["result"].(map[string]any)
	if result["stopReason"] != "cancelled" || got["id"] != 7 {
		t.Fatalf("%v", got)
	}
}
func TestAcpPromptBlockError(t *testing.T) {
	got := AcpPromptBlockError("x", nil)
	if got["error"].(map[string]any)["code"] != INVALID_PARAMS {
		t.Fatalf("%v", got)
	}
}
