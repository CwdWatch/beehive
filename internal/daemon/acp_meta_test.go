package daemon

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func TestBeehiveMetaWireNames(t *testing.T) {
	got, err := json.Marshal(BeehiveSessionMeta{Quiescence: &BeehiveQuiescenceMeta{OutstandingSubagents: 1, RemainingAutonomousContinuations: 2, OutstandingBackgroundJobs: 3}})
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err = json.Unmarshal(got, &value); err != nil {
		t.Fatal(err)
	}
	q := value["quiescence"].(map[string]any)
	if q["outstandingSubagents"] != float64(1) || q["outstandingBackgroundJobs"] != float64(3) {
		t.Fatalf("%s", got)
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
