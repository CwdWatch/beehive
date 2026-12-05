package daemon

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func TestBeehiveMetaWireNames(t *testing.T) {
	falseValue := false
	zero := uint64(0)
	phase := BeehiveTerminalQuiescence
	got, err := json.Marshal(BeehiveSessionMeta{
		PromptTurnID:               &zero,
		Phase:                      &phase,
		TerminalQuiescenceExpected: &falseValue,
		CWD:                        &BeehiveCwdMeta{Requested: "/requested", Actual: "/actual"},
		Quiescence:                 &BeehiveQuiescenceMeta{OutstandingSubagents: 1, RemainingAutonomousContinuations: 2, OutstandingBackgroundJobs: 3},
		Goal:                       &BeehiveGoalMeta{Status: "active"},
		Refinement:                 &BeehiveRefinementMeta{Status: "completed"},
		AgentMessage:               &BeehiveAgentMessageMeta{ToolCallID: "call-1"},
		Compaction:                 &BeehiveCompactionMeta{},
		Subagents:                  &[]BeehiveSubagentMeta{},
		Autonomous:                 &BeehiveAutonomousMeta{Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"promptTurnId":0,"phase":"terminalQuiescence","terminalQuiescenceExpected":false,"cwd":{"requested":"/requested","actual":"/actual"},"quiescence":{"outstandingSubagents":1,"remainingAutonomousContinuations":2,"outstandingBackgroundJobs":3},"goal":{"status":"active"},"refinement":{"status":"completed"},"agentMessage":{"toolCallId":"call-1"},"compaction":{},"subagents":[],"autonomous":{"enabled":true,"continuationsUsed":0,"turnsUsed":0,"tokensUsed":0}}`
	if string(got) != want {
		t.Fatalf("wire mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestBeehiveSessionMetaDefaultsAndUnknownFields(t *testing.T) {
	var meta BeehiveSessionMeta
	if err := json.Unmarshal([]byte(`{"futureField":true}`), &meta); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{}` {
		t.Fatalf("default metadata serialized as %s", got)
	}
}

func TestAcpStopReasonPrecedence(t *testing.T) {
	length := types.StopReasonLength
	if got := AcpStopReasonForStatus(true, nil, &length); got != AcpStopCancelled {
		t.Fatal(got)
	}
	status := &core.AgentAutonomousStatus{Enabled: true, TurnsUsed: 3, Limits: core.AutonomousLimits{MaxTurns: 3}}
	if got := AcpStopReasonForStatus(false, status, &length); got != AcpStopMaxTurnRequests {
		t.Fatal(got)
	}
	status.TurnsUsed = 1
	if got := AcpStopReasonForStatus(false, status, &length); got != AcpStopMaxTokens {
		t.Fatal(got)
	}
}
