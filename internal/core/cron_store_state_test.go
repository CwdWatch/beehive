package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadJobsStateRejectsInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	fixture := append([]byte(`{"jobs":[],"dispatches":[{"id":"`), 0xff)
	fixture = append(fixture, []byte(`","jobId":"job","claimedAt":"now","scheduledFor":"later"}]}`)...)
	if err := os.WriteFile(path, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	want := CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}
	if got := ReadJobsState(path); !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded state = %#v, want %#v", got, want)
	}
}

func TestCronJobMetadataNullAndAbsent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	base := `"status":"active","activeSessionId":"live","sessionId":"session","sessionFile":"/session","cwd":"/","prompt":"run","schedule":{"kind":"once","expression":"in 1m","intervalMs":null},"createdAt":"now","updatedAt":"now"`
	fixture := `{"jobs":[{"id":"absent",` + base + `},{"id":"null",` + base + `,"source":null,"runtimeKind":null,"deliveryMode":null,"label":null,"nextRunAt":null,"lastRunAt":null,"lastSkippedAt":null,"lastError":null},{"id":"invalid",` + base + `,"runCount":null}],"dispatches":[]}`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	job := AgentCronJob{Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "now", UpdatedAt: "now"}
	absent, null := job, job
	absent.ID, null.ID = "absent", "null"
	want := CronJobsState{Jobs: []AgentCronJob{absent, null}, Dispatches: []AgentCronDispatchRecord{}}
	got := ReadJobsState(path)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded state = %#v, want %#v", got, want)
	}
	if artifact := ReadScheduledJobsArtifact(path); !reflect.DeepEqual(artifact, want.Jobs) {
		t.Fatalf("artifact jobs = %#v, want %#v", artifact, want.Jobs)
	}
	if err := WriteJobsState(path, got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var written struct {
		Jobs []map[string]json.RawMessage `json:"jobs"`
	}
	if err := json.Unmarshal(raw, &written); err != nil {
		t.Fatal(err)
	}
	for _, job := range written.Jobs {
		for _, key := range []string{"source", "runtimeKind", "deliveryMode", "label", "nextRunAt", "lastRunAt", "lastSkippedAt", "lastError"} {
			if _, ok := job[key]; ok {
				t.Errorf("nil metadata %s was serialized", key)
			}
		}
		if string(job["runCount"]) != "0" {
			t.Errorf("runCount = %s, want 0", job["runCount"])
		}
		var schedule map[string]json.RawMessage
		if err := json.Unmarshal(job["schedule"], &schedule); err != nil {
			t.Fatal(err)
		}
		if _, ok := schedule["intervalMs"]; ok {
			t.Error("nil intervalMs was serialized")
		}
	}
}

func TestReadJobsStateIgnoresNoncanonicalMetadataNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	fixture := `{"jobs":[{"id":"job","status":"active","activeSessionId":"live","sessionId":"session","sessionFile":"/session","cwd":"/","prompt":"run","schedule":{"kind":"once","expression":"in 1m"},"createdAt":"2023-11-14T22:13:20.000Z","updatedAt":"2023-11-14T22:13:20.000Z","source":"cron","Source":"heartbeat","RuntimeKind":"agent","DeliveryMode":"invalid","Label":"alias","RunCount":99}],"dispatches":[]}`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	got := ReadJobsState(path)
	want := CronJobsState{Jobs: []AgentCronJob{{ID: "job", Status: JobStatusActive, Source: stringPtr("cron"), ActiveSessionID: "live", SessionID: "session", SessionFile: "/session", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "2023-11-14T22:13:20.000Z", UpdatedAt: "2023-11-14T22:13:20.000Z"}}, Dispatches: []AgentCronDispatchRecord{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded state = %#v, want %#v", got, want)
	}
}

func TestReadJobsStateIgnoresFieldAliasesAtEveryLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	fixture := `{"jobs":[{"id":"job","ID":7,"status":"active","Status":"invalid","activeSessionId":"live","sessionId":"session","sessionFile":"/session","cwd":"/","prompt":"run","schedule":{"kind":"interval","expression":"every 1m","IntervalMs":60,"Kind":"invalid"},"createdAt":"now","updatedAt":"now"}],"dispatches":[{"id":"dispatch","ID":7,"jobId":"job","JobId":false,"claimedAt":"now","scheduledFor":"later"}]}`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	got := ReadJobsState(path)
	want := CronJobsState{
		Jobs:       []AgentCronJob{{ID: "job", Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindInterval, Expression: "every 1m"}, CreatedAt: "now", UpdatedAt: "now"}},
		Dispatches: []AgentCronDispatchRecord{{ID: "dispatch", JobID: "job", ClaimedAt: "now", ScheduledFor: "later"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded state = %#v, want %#v", got, want)
	}
}

func TestIsoFromMillisUsesFixedMillisecondPrecision(t *testing.T) {
	if got := IsoFromMillis(0); got != "1970-01-01T00:00:00.000Z" {
		t.Fatalf("IsoFromMillis(0) = %q, want fixed millisecond precision", got)
	}
}

func TestStateTimestampComparisonMatchesRustUnsignedParsing(t *testing.T) {
	beforeEpoch := AgentCronJob{UpdatedAt: "1969-12-31T23:59:59.999Z"}
	epoch := AgentCronJob{UpdatedAt: "1970-01-01T00:00:00.000Z"}
	if isAtLeastAsFresh(epoch, beforeEpoch) || !isAtLeastAsFresh(beforeEpoch, epoch) {
		t.Fatal("pre-epoch timestamps did not use the Rust u64 conversion semantics")
	}
	got, ok := parseISOMillis("1970-01-01T00:00+01:00:59")
	if want := ^uint64(0) - 3_599_999; !ok || got != want {
		t.Fatalf("parseISOMillis with extra offset component = (%d, %t), want (%d, true)", got, ok, want)
	}
}

func TestReadJobsStateSkipsMalformedRowsAndMergeUsesParsedTimestamps(t *testing.T) {
	interval := uint64(60_000)
	valid := AgentCronJob{ID: "valid", Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session.jsonl", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindInterval, Expression: "every 1m", IntervalMs: &interval}, CreatedAt: IsoFromMillis(1_700_000_000_000), UpdatedAt: IsoFromMillis(1_700_000_000_000)}
	encoded, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/jobs.json"
	badRequiredString := `{"id":null,"status":"active","activeSessionId":"live","sessionId":"session","sessionFile":"/session.jsonl","cwd":"/","prompt":"run","schedule":{"kind":"once","expression":"once"},"createdAt":"now","updatedAt":"now"}`
	badScheduleExpression := `{"id":"bad-schedule","status":"active","activeSessionId":"live","sessionId":"session","sessionFile":"/session.jsonl","cwd":"/","prompt":"run","schedule":{"kind":"once","expression":null},"createdAt":"now","updatedAt":"now"}`
	badRunCount := `{"id":"bad-count","status":"active","activeSessionId":"live","sessionId":"session","sessionFile":"/session.jsonl","cwd":"/","prompt":"run","schedule":{"kind":"once","expression":"once"},"createdAt":"now","updatedAt":"now","runCount":null}`
	badDispatch := `{"id":null,"jobId":"job","claimedAt":"now","scheduledFor":"now"}`
	data := `{"jobs":[17,{"id":"incomplete"},` + badRequiredString + `,` + badScheduleExpression + `,` + badRunCount + `,` + string(encoded) + `],"dispatches":[false,` + badDispatch + `]}`
	if err = os.WriteFile(path, []byte(data), 0600); err != nil {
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
	if got := MergeFreshJobs([]AgentCronJob{stale, fresh}, nil); len(got) != 1 || got[0].UpdatedAt != fresh.UpdatedAt {
		t.Fatalf("duplicate current jobs were not collapsed to the freshest record: %+v", got)
	}
	if got := resolveCronPath("alpha/../beta"); got != "/beta" {
		t.Fatalf("resolveCronPath = %q", got)
	}
}

func TestWriteJobsStateUsesDurablePrivateJSON(t *testing.T) {
	path := t.TempDir() + "/nested/jobs.json"
	state := CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}
	if err := WriteJobsState(path, state); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	expected = append(expected, '\n')
	if string(raw) != string(expected) {
		t.Fatalf("written jobs state differs from pretty JSON plus newline: %q", raw)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("jobs state permissions = %#o, want 0600", info.Mode().Perm())
	}
}

func TestWriteJobsStatePreservesUnicodeSeparators(t *testing.T) {
	path := t.TempDir() + "/jobs.json"
	state := CronJobsState{Jobs: []AgentCronJob{{Prompt: "a\u2028b\u2029c \\u2028"}}}
	if err := WriteJobsState(path, state); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("a\u2028b\u2029c \\\\u2028")) {
		t.Fatalf("unexpected JSON string encoding: %s", raw)
	}
}

func TestWriteJobsStatePropagatesRenameFailure(t *testing.T) {
	path := t.TempDir() + "/jobs.json"
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := WriteJobsState(path, CronJobsState{}); err == nil {
		t.Fatal("expected failure when replacing a directory with a file")
	}
}

func TestCronStateLockUsesLockDirectory(t *testing.T) {
	path := t.TempDir() + "/jobs.json"
	lockPath := LockPathFor(path)
	called := false
	lockWasDirectory := false
	store := NewAgentCronJobStore(path)
	if err := store.withFileLocks([]string{path, path}, func() error {
		called = true
		info, err := os.Stat(lockPath)
		if err != nil {
			return err
		}
		lockWasDirectory = info.IsDir()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !called || !lockWasDirectory {
		t.Fatalf("cron state lock was not held as a directory: called=%t directory=%t", called, lockWasDirectory)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("cron state lock remains after the operation: %v", err)
	}
}

func TestCronStateLockFailureReturnsSkipped(t *testing.T) {
	parentFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parentFile, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	store := NewAgentCronJobStore(filepath.Join(parentFile, "jobs.json"))
	err := store.withFileLocks([]string{store.FilePath}, func() error { return nil })
	if err == nil || err.Error() != "cron jobs state lock not acquired; skipped" {
		t.Fatalf("lock failure = %v, want generic skipped error", err)
	}
}

func TestRecoverInterruptedInStateFiltersDispatchIDs(t *testing.T) {
	now := uint64(1_700_000_000_000)
	state := CronJobsState{
		Jobs: []AgentCronJob{
			{ID: "once", Status: JobStatusActive, Schedule: AgentCronSchedule{Kind: ScheduleKindOnce}},
			{ID: "interval", Status: JobStatusActive, Schedule: AgentCronSchedule{Kind: ScheduleKindInterval}},
		},
		Dispatches: []AgentCronDispatchRecord{
			{ID: "once-dispatch", JobID: "once"},
			{ID: "interval-dispatch", JobID: "interval"},
		},
	}
	recovered := make([]AgentCronJob, 0)
	recoverInterruptedInState(&state, now, &recovered, map[string]struct{}{"once-dispatch": {}})
	if len(state.Dispatches) != 1 || state.Dispatches[0].ID != "interval-dispatch" {
		t.Fatalf("unselected dispatches were not retained: %+v", state.Dispatches)
	}
	if len(recovered) != 1 || recovered[0].ID != "once" || recovered[0].Status != JobStatusCompleted || recovered[0].UpdatedAt != IsoFromMillis(now) || recovered[0].LastError == nil || *recovered[0].LastError != "Interrupted before scheduled operation completion" {
		t.Fatalf("selected interrupted job was not recovered: %+v", recovered)
	}
	if state.Jobs[1].Status != JobStatusActive || state.Jobs[1].LastError != nil {
		t.Fatalf("unselected job was changed: %+v", state.Jobs[1])
	}
}
