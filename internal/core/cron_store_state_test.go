package core

import (
	"encoding/json"
	"os"
	"testing"
)

func TestReadJobsStateSkipsMalformedRowsAndMergeUsesParsedTimestamps(t *testing.T) {
	interval := uint64(60_000)
	valid := AgentCronJob{ID: "valid", Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session.jsonl", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindInterval, Expression: "every 1m", IntervalMs: &interval}, CreatedAt: IsoFromMillis(1_700_000_000_000), UpdatedAt: IsoFromMillis(1_700_000_000_000)}
	encoded, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/jobs.json"
	if err = os.WriteFile(path, []byte(`{"jobs":[17,{"id":"incomplete"},`+string(encoded)+`],"dispatches":[false]}`), 0600); err != nil {
		t.Fatal(err)
	}
	state := ReadJobsState(path)
	if len(state.Jobs) != 1 || state.Jobs[0].ID != valid.ID || len(state.Dispatches) != 0 {
		t.Fatalf("malformed rows were not skipped: %+v", state)
	}
	stale := AgentCronJob{ID: "job", UpdatedAt: "not-an-iso-date"}
	fresh := AgentCronJob{ID: "job", UpdatedAt: IsoFromMillis(1_700_000_000_000)}
	if got := MergeFreshJobs([]AgentCronJob{stale}, []AgentCronJob{fresh}); len(got) != 1 || got[0].UpdatedAt != fresh.UpdatedAt {
		t.Fatalf("valid candidate did not replace invalid current: %+v", got)
	}
	if got := MergeFreshJobs([]AgentCronJob{fresh}, []AgentCronJob{stale}); len(got) != 1 || got[0].UpdatedAt != fresh.UpdatedAt {
		t.Fatalf("invalid candidate replaced valid current: %+v", got)
	}
	if got := resolveCronPath("alpha/../beta"); got != "/beta" {
		t.Fatalf("resolveCronPath = %q", got)
	}
}
