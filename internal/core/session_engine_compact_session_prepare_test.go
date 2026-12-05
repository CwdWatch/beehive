package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestSessionContextMessagesToLoopReadsWireMessages(t *testing.T) {
	wire := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hello"}],"timestamp":7}`)
	messages := sessionContextMessagesToLoop([]types.AgentMessage{{Raw: wire}})
	if len(messages) != 1 || messages[0].RoleName() != "user" || messages[0].User == nil {
		t.Fatalf("converted messages = %#v", messages)
	}
}
