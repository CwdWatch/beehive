package core

import "testing"

func TestSessionArtifactPartitioningAndDispatchMigration(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	dir := t.TempDir()
	dirA, dirB := dir+"/a", dir+"/b"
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
	pathA, pathB := dirA+"/"+SessionScheduledJobsFilename, dirB+"/"+SessionScheduledJobsFilename
	stateA, stateB := ReadJobsState(pathA), ReadJobsState(pathB)
	if len(stateA.Jobs) != 1 || stateA.Jobs[0].ID != jobA.ID || len(stateB.Jobs) != 1 || stateB.Jobs[0].ID != jobB.ID {
		t.Fatalf("jobs were not partitioned: A=%+v B=%+v", stateA.Jobs, stateB.Jobs)
	}
	stateA.Dispatches = []AgentCronDispatchRecord{{ID: "dispatch-a", JobID: jobA.ID, ClaimedAt: IsoFromMillis(now), ScheduledFor: IsoFromMillis(now)}}
	if err := WriteJobsState(pathA, stateA); err != nil {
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
	stateA, stateB = ReadJobsState(pathA), ReadJobsState(pathB)
	if len(stateA.Jobs) != 0 || len(stateA.Dispatches) != 0 || len(stateB.Jobs) != 2 || len(stateB.Dispatches) != 1 || stateB.Dispatches[0].JobID != jobA.ID {
		t.Fatalf("job/dispatch migration failed: A=%+v B=%+v", stateA, stateB)
	}
	jobs = append(jobs, AgentCronJob{SessionID: "unregistered"})
	if err = store.WriteJobsSessionArtifacts(jobs); err == nil {
		t.Fatal("unregistered session artifact was accepted")
	}
}
