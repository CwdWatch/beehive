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

func TestScanScheduledJobsIncludesDirectChildPartitions(t *testing.T) {
	root := t.TempDir()
	jobs := []core.AgentCronJob{{ID: "root"}, {ID: "child"}}
	for path, id := range map[string]string{
		filepath.Join(root, "session-artifacts", "partition", core.SessionScheduledJobsFilename):                    "root",
		filepath.Join(root, "session-artifacts", "partition", "child-partition", core.SessionScheduledJobsFilename): "child",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(struct {
			Jobs []core.AgentCronJob `json:"jobs"`
		}{Jobs: []core.AgentCronJob{{ID: id, Status: core.JobStatusActive, Schedule: core.AgentCronSchedule{Kind: core.ScheduleKindOnce}}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := ScanScheduledJobs(root)
	if len(got) != len(jobs) {
		t.Fatalf("got %d jobs, want %d", len(got), len(jobs))
	}
	page, next := PageCronJobs(got, 1, 1)
	if len(page) != 1 || page[0].ID != "child" || next != 2 {
		t.Fatalf("page=%v next=%d", page, next)
	}
	page, next = PageCronJobs(got, 0, 0)
	if len(page) != 2 || next != 2 {
		t.Fatalf("unbounded page=%v next=%d", page, next)
	}
}

func TestScanScheduledJobsFollowsArtifactDirectorySymlinks(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	child := filepath.Join(root, "child")
	for _, dir := range []string{target, child, filepath.Join(root, "session-artifacts")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	job := `{"jobs":[{"id":"linked","status":"active","activeSessionId":"a","sessionId":"s","sessionFile":"/s","cwd":"/","prompt":"p","schedule":{"kind":"once","expression":"at noon"},"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(child, core.SessionScheduledJobsFilename), []byte(job), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(child, filepath.Join(target, "child-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "session-artifacts", "partition-link")); err != nil {
		t.Fatal(err)
	}
	jobs := ScanScheduledJobs(root)
	if len(jobs) != 1 || jobs[0].ID != "linked" {
		t.Fatalf("jobs=%+v", jobs)
	}
}

func TestScanScheduledJobsSkipsInvalidRowsIndividually(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session-artifacts", "partition", core.SessionScheduledJobsFilename)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"jobs":[{"id":"good","status":"active","activeSessionId":"a","sessionId":"s","sessionFile":"/s","cwd":"/","prompt":"p","schedule":{"kind":"interval","expression":"every 5m","intervalMs":300000},"createdAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-01T00:00:00.000Z","nextRunAt":"2026-01-01T00:05:00.000Z","runCount":2},{"id":"bad","status":"unknown"},{"id":17}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	jobs := ScanScheduledJobs(root)
	if len(jobs) != 1 || jobs[0].ID != "good" || jobs[0].NextRunAt == nil || *jobs[0].NextRunAt != "2026-01-01T00:05:00.000Z" || jobs[0].RunCount != 2 {
		t.Fatalf("jobs=%+v", jobs)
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

func TestPassiveCatalogSnapshotRefreshAndInvalidate(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(root, "sessions", "passive.jsonl")
	if err := os.MkdirAll(filepath.Dir(session), 0700); err != nil {
		t.Fatal(err)
	}
	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": "passive", "timestamp": "2026-10-04T00:00:00Z", "cwd": "/c"})
	state, _ := json.Marshal(map[string]any{"type": "session_state", "id": "passive", "timestamp": "2026-10-04T00:00:01Z", "state": map[string]any{"status": "active"}})
	if err := os.WriteFile(session, append(append(header, '\n'), append(state, '\n')...), 0600); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(root, "session-artifacts", "partition", core.SessionScheduledJobsFilename)
	if err := os.MkdirAll(filepath.Dir(artifact), 0700); err != nil {
		t.Fatal(err)
	}
	job := core.AgentCronJob{ID: "passive-job", Status: core.JobStatusActive, SessionFile: session, Schedule: core.AgentCronSchedule{Kind: core.ScheduleKindOnce}}
	data, err := json.Marshal(struct {
		Jobs []core.AgentCronJob `json:"jobs"`
	}{[]core.AgentCronJob{job}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(artifact, data, 0600); err != nil {
		t.Fatal(err)
	}
	catalog := PassiveCatalog{AgentDir: root}
	rows, err := catalog.Rows(context.Background(), false)
	if err != nil || len(rows) != 1 || rows[0].Job.ID != "passive-job" {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	catalog.Invalidate()
	os.Remove(artifact)
	rows, err = catalog.Rows(context.Background(), false)
	if err != nil || len(rows) != 0 {
		t.Fatalf("after invalidate rows=%v err=%v", rows, err)
	}
}
