package daemon

import (
	"encoding/json"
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
