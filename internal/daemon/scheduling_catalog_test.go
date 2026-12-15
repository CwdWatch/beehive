package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestScanScheduledJobsReadsAllSessions(t *testing.T) {
	home := t.TempDir()
	store := core.NewSessionArtifactCronJobStore()
	jobs := []core.AgentCronJob{
		{ID: "root", SessionID: "one", Status: core.JobStatusActive},
		{ID: "child", SessionID: "two", Status: core.JobStatusActive},
	}
	for _, job := range jobs {
		store.RegisterSessionArtifact(job.SessionID, filepath.Join(home, "session-artifacts", job.SessionID))
	}
	if err := store.WriteJobsSessionArtifacts(jobs); err != nil {
		t.Fatal(err)
	}
	got := ScanScheduledJobs(home)
	if len(got) != len(jobs) {
		t.Fatalf("jobs=%v", got)
	}
	page, next := PageCronJobs(got, 1, 1)
	if len(page) != 1 || next != 2 {
		t.Fatalf("page=%v next=%d", page, next)
	}
}

type schedulingTestSource struct {
	jobs       [][]core.AgentCronJob
	heartbeats [][]json.RawMessage
}

func (s schedulingTestSource) WorkerCronJobs() ([][]core.AgentCronJob, error)    { return s.jobs, nil }
func (s schedulingTestSource) PassiveCronJobs(bool) ([]core.AgentCronJob, error) { return nil, nil }
func (s schedulingTestSource) WorkerHeartbeats() ([][]json.RawMessage, error) {
	return s.heartbeats, nil
}
func (s schedulingTestSource) PassiveHeartbeatRows() ([]json.RawMessage, error) { return nil, nil }

func TestExecuteSchedulingCommandResponseWire(t *testing.T) {
	job := core.AgentCronJob{ID: "job-1", Status: core.JobStatusActive}
	catalog := SchedulingCatalog{Source: schedulingTestSource{jobs: [][]core.AgentCronJob{{job}}}}
	response := ExecuteSchedulingCommand(catalog, nil, "client", json.RawMessage(`{"id":"req-1","type":"cron_list"}`))
	if !response.Success || response.ID != "req-1" || response.Command != "cron_list" || response.Type != "response" {
		t.Fatalf("response=%+v", response)
	}
	var data struct {
		Jobs []core.AgentCronJob `json:"jobs"`
	}
	if err := json.Unmarshal(response.Data, &data); err != nil || len(data.Jobs) != 1 || data.Jobs[0].ID != "job-1" {
		t.Fatalf("data=%s err=%v", response.Data, err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err = json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["success"] != true || wire["type"] != "response" || wire["id"] != "req-1" {
		t.Fatalf("wire=%s", encoded)
	}
}

func TestExecuteSchedulingCommandMapsCatalogErrorsToFailureResponse(t *testing.T) {
	response := ExecuteSchedulingCommand(SchedulingCatalog{}, nil, "client", json.RawMessage(`{"id":"req-2","type":"cron_list"}`))
	if response.Success || response.Error != "scheduling catalog source is required" || response.ID != "req-2" {
		t.Fatalf("response=%+v", response)
	}
}

func TestParseHeartbeatEditValidationAndCanonicalMode(t *testing.T) {
	if _, err := ParseHeartbeatEdit(nil); err == nil || err.Error() != "Heartbeat edit payload is required" {
		t.Fatalf("error=%v", err)
	}
	edit, err := ParseHeartbeatEdit(json.RawMessage(`{"prompt":"p","schedule":"every 1h","deliveryMode":"follow_up","label":null}`))
	if err != nil || edit.Prompt != "p" || edit.ScheduleText != "every 1h" || edit.DeliveryMode != core.DeliveryModeFollowUp || edit.Label != nil {
		t.Fatalf("edit=%+v err=%v", edit, err)
	}
}

type denyingSchedulingPolicy struct {
	schedulingTestSource
	denied string
}

func (p denyingSchedulingPolicy) AuthorizeSchedulingCommand(command, _ string) error {
	if command == p.denied {
		return fmt.Errorf("permission denied")
	}
	return nil
}
func (denyingSchedulingPolicy) AddScheduledJob(json.RawMessage) (json.RawMessage, string, bool, error) {
	return nil, "", false, fmt.Errorf("unexpected scheduled job mutation")
}
func (denyingSchedulingPolicy) ManagePassiveHeartbeat(string, string, string, *core.HeartbeatEdit) (json.RawMessage, bool, error) {
	return nil, false, fmt.Errorf("unexpected scheduling mutation")
}
func (denyingSchedulingPolicy) ManageWorkerHeartbeat(string, string, string, *core.HeartbeatEdit) (json.RawMessage, error) {
	return nil, fmt.Errorf("unexpected scheduling mutation")
}
func (denyingSchedulingPolicy) CancelWorkerCron(string) (json.RawMessage, bool, error) {
	return nil, false, fmt.Errorf("unexpected scheduling mutation")
}
func (denyingSchedulingPolicy) CancelPassiveCron(string) (json.RawMessage, bool, error) {
	return nil, false, fmt.Errorf("unexpected scheduling mutation")
}
func (denyingSchedulingPolicy) PromoteOwnedSession(string, string) error {
	return fmt.Errorf("unexpected scheduling mutation")
}

func TestSchedulingCommandAuthorizationFailureUsesFailureEnvelope(t *testing.T) {
	ops := denyingSchedulingPolicy{denied: "cron_cancel"}
	response := ExecuteSchedulingCommand(SchedulingCatalog{}, ops, "client", json.RawMessage(`{"id":"req-3","type":"cron_cancel","jobId":"j"}`))
	if response.Success || response.Error != "permission denied" || response.Command != "cron_cancel" {
		t.Fatalf("response=%+v", response)
	}
}

func TestPassiveCatalogSkipsOwnedTranscript(t *testing.T) {
	root := t.TempDir()
	seedScheduledTranscript(t, root, `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}`+"\n"+`{"type":"session_state","id":"s","timestamp":"2026-01-01T00:00:01Z","state":{"status":"active"}}`)
	store := core.NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("s", filepath.Join(root, "session-artifacts", "s"))
	job := core.AgentCronJob{ID: "job", SessionID: "s", SessionFile: "s", Status: core.JobStatusActive}
	if err := store.WriteJobsSessionArtifacts([]core.AgentCronJob{job}); err != nil {
		t.Fatal(err)
	}
	catalog := PassiveCatalog{AgentDir: root, IsOwned: func(path, canonical string) bool { return path == "s" }}
	if rows := catalog.scan(); len(rows) != 0 {
		t.Fatalf("owned rows: %v", rows)
	}
	transcripts, err := core.TranscriptsForHome(root)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := transcripts.Database().QueryRow(`SELECT count(*) FROM session_info_stats WHERE session_id = 's'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("passive scan folded a worker-owned transcript")
	}
}

func TestPassiveCatalogSnapshotRefreshAndInvalidate(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(root, "sessions", "passive.jsonl")
	if err := os.MkdirAll(filepath.Dir(session), 0700); err != nil {
		t.Fatal(err)
	}
	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": "passive", "timestamp": "2026-10-04T00:00:00Z", "cwd": "/c"})
	state, _ := json.Marshal(map[string]any{"type": "session_state", "id": "passive", "timestamp": "2026-10-04T00:00:01Z", "state": map[string]any{"status": "active"}})
	transcripts, err := core.TranscriptsForHome(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), "passive", string(header)); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), "passive", string(state)); err != nil {
		t.Fatal(err)
	}
	job := core.AgentCronJob{ID: "passive-job", SessionID: "partition", Status: core.JobStatusActive, SessionFile: session, Schedule: core.AgentCronSchedule{Kind: core.ScheduleKindOnce}}
	store := core.NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact(job.SessionID, filepath.Join(root, "session-artifacts", job.SessionID))
	if err := store.WriteJobsSessionArtifacts([]core.AgentCronJob{job}); err != nil {
		t.Fatal(err)
	}
	catalog := PassiveCatalog{AgentDir: root}
	rows, err := catalog.Rows(context.Background(), false)
	if err != nil || len(rows) != 1 || rows[0].Job.ID != "passive-job" {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	catalog.Invalidate()
	if _, err := store.Cancel(job.ID, core.NowMillis()); err != nil {
		t.Fatal(err)
	}
	rows, err = catalog.Rows(context.Background(), false)
	if err != nil || len(rows) != 0 {
		t.Fatalf("after invalidate rows=%v err=%v", rows, err)
	}
}
