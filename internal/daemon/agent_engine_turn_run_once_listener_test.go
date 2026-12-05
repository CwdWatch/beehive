package daemon

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestRunOnceListenerProviderBlockRecoveryAndFiltering(t *testing.T) {
	prompt := "try another approach"
	raw, _ := json.Marshal(map[string]any{"kind": "refusal"})
	assistant := agent.AgentMessage{Assistant: &agent.AssistantMessage{StopReason: agent.StopReasonStop, Diagnostics: []agent.AssistantMessageDiagnostic{{Kind: "provider_stream_failure", Details: map[string]any{"kind": "refusal"}}}}}
	listener := RunOnceEventListener{actions: ProviderBlockActions{HideReply: true, Prompt: &prompt, HidePrompt: true}}
	if listener.publish(assistant) {
		t.Fatal("blocked reply should be hidden")
	}
	user := agent.AgentMessage{User: &agent.UserMessage{Content: prompt}}
	if listener.publish(user) {
		t.Fatal("recovery prompt should be hidden")
	}
	if got := ProviderBlockDiagnostic("stop", false, []map[string]any{{"kind": "provider_stream_failure", "details": map[string]any{"kind": "refusal"}}}); got != "refusal" {
		t.Fatalf("diagnostic=%q", got)
	}
	var claimed atomic.Bool
	if !ClaimProviderBlockRecovery("refusal", &claimed) || ClaimProviderBlockRecovery("safety", &claimed) {
		t.Fatal("recovery gate did not allow exactly one claim")
	}
	_ = raw
}
