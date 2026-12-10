package core

import (
	"reflect"
	"testing"
)

func TestRebindSessionJobsMovesPendingDispatchToDestination(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	home := t.TempDir()
	a, b := home+"/session-artifacts/old", home+"/session-artifacts/new"
	nowValue := now
	store := NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("old", a)
	store.RegisterSessionArtifact("new", b)
	job, err := store.Create(CreateAgentCronJobInput{ActiveSessionID: "worker", SessionID: "old", SessionFile: "/work/old.jsonl", Cwd: "/work", Prompt: "check", ScheduleText: "every 10m", Now: &nowValue})
	if err != nil {
		t.Fatal(err)
	}
	dispatch := AgentCronDispatchRecord{ID: "pending", JobID: job.ID, ClaimedAt: IsoFromMillis(now), ScheduledFor: IsoFromMillis(now)}
	if err := writeCronTestState(store, "old", CronJobsState{Jobs: []AgentCronJob{job}, Dispatches: []AgentCronDispatchRecord{dispatch}}); err != nil {
		t.Fatal(err)
	}
	rebound, err := store.RebindSessionJobs(SessionBinding{ActiveSessionID: "worker", SessionID: "new", SessionFile: "/work/new.jsonl", Cwd: "/work"})
	if err != nil || len(rebound) != 1 || rebound[0].SessionID != "new" {
		t.Fatalf("rebound=%+v, err=%v", rebound, err)
	}
	reopened := NewSessionArtifactCronJobStore()
	reopened.RegisterSessionArtifact("new", b)
	jobs, err := reopened.List()
	if err != nil || !reflect.DeepEqual(jobs, rebound) {
		t.Fatalf("destination-only reopen found %+v, err=%v", jobs, err)
	}
	if dest, _ := readCronTestState(store, "new"); !reflect.DeepEqual(dest.Dispatches, []AgentCronDispatchRecord{dispatch}) {
		t.Fatalf("destination dispatches: %+v", dest.Dispatches)
	}
	if old, _ := readCronTestState(store, "old"); len(old.Jobs) != 0 || len(old.Dispatches) != 0 {
		t.Fatalf("source retains migrated work: %+v", old)
	}
}

func TestSessionArtifactPartitioningAndDispatchMigration(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	dir := t.TempDir()
	dirA, dirB := dir+"/session-artifacts/session-1", dir+"/session-artifacts/session-2"
	store := NewSessionArtifactCronJobStore()
	if !store.RegisterSessionArtifact("session-1", dirA) || store.RegisterSessionArtifact("session-1", dirA) || !store.RegisterSessionArtifact("session-2", dirB) {
		t.Fatal("artifact registration was not idempotent")
	}
	create := func(session, prompt string) AgentCronJob {
		nowValue := now
		job, err := store.Create(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: session, SessionFile: "/work/session.jsonl", Cwd: "/work", Prompt: prompt, ScheduleText: "every 10m", Now: &nowValue})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	jobA := create("session-1", "job a")
	jobB := create("session-2", "job b")
	stateA, _ := readCronTestState(store, "session-1")
	stateB, _ := readCronTestState(store, "session-2")
	if len(stateA.Jobs) != 1 || stateA.Jobs[0].ID != jobA.ID || len(stateB.Jobs) != 1 || stateB.Jobs[0].ID != jobB.ID {
		t.Fatalf("jobs were not partitioned: A=%+v B=%+v", stateA.Jobs, stateB.Jobs)
	}
	stateA.Dispatches = []AgentCronDispatchRecord{{ID: "dispatch-a", JobID: jobA.ID, ClaimedAt: IsoFromMillis(now), ScheduledFor: IsoFromMillis(now)}}
	if err := writeCronTestState(store, "session-1", stateA); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	for i := range jobs {
		if jobs[i].ID == jobA.ID {
			jobs[i].SessionID = "session-2"
		}
	}
	if err = store.WriteJobsSessionArtifacts(jobs); err != nil {
		t.Fatal(err)
	}
	stateA, _ = readCronTestState(store, "session-1")
	stateB, _ = readCronTestState(store, "session-2")
	if len(stateA.Jobs) != 0 || len(stateA.Dispatches) != 0 || len(stateB.Jobs) != 2 || len(stateB.Dispatches) != 1 || stateB.Dispatches[0].JobID != jobA.ID {
		t.Fatalf("job/dispatch migration failed: A=%+v B=%+v", stateA, stateB)
	}
	jobs = append(jobs, AgentCronJob{SessionID: "unregistered"})
	if err = store.WriteJobsSessionArtifacts(jobs); err == nil {
		t.Fatal("unregistered session artifact was accepted")
	}
}
