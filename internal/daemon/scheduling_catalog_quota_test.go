package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestPassiveQuotaWakeCatalogState(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(root, "session.jsonl")
	sessionData := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}` + "\n" + `{"type":"session_state","id":"s","timestamp":"2026-01-01T00:00:01Z","state":{"status":"active"}}` + "\n"
	if err := os.WriteFile(session, []byte(sessionData), 0600); err != nil {
		t.Fatal(err)
	}
	label, source, next := "quota-resume", "quota_resume", "2026-01-01T01:00:00.000Z"
	job := core.AgentCronJob{ID: "wake", Status: core.JobStatusActive, Source: &source, Label: &label, ActiveSessionID: "a", SessionID: "s", SessionFile: session, Cwd: "/", Prompt: "resume marker", Schedule: core.AgentCronSchedule{Kind: core.ScheduleKindOnce, Expression: "at " + next}, CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-01T00:00:00.000Z", NextRunAt: &next}
	completed := job
	completed.ID = "spent"
	completed.Status = core.JobStatusCompleted
	completed.NextRunAt = nil
	completed.RunCount = 1
	artifact := filepath.Join(root, "session-artifacts", "s", core.SessionScheduledJobsFilename)
	if err := os.MkdirAll(filepath.Dir(artifact), 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"jobs": []core.AgentCronJob{job, completed}, "dispatches": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(artifact, data, 0600); err != nil {
		t.Fatal(err)
	}
	catalog := PassiveCatalog{AgentDir: root}
	for _, tc := range []struct {
		inactive bool
		want     []core.AgentCronJob
	}{{false, []core.AgentCronJob{job}}, {true, []core.AgentCronJob{job, completed}}} {
		rows, err := catalog.Rows(context.Background(), tc.inactive)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]core.AgentCronJob, 0, len(rows))
		for _, row := range rows {
			got = append(got, row.Job)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("includeInactive=%v: got %+v, want %+v", tc.inactive, got, tc.want)
		}
	}
}

// The persisted shape is written independently of the Go job type, so this
// also checks that passive display preserves the completed wake result.
func TestPassiveQuotaWakePersistedResult(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(session, []byte(`{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}`+"\n"+`{"type":"session_state","id":"s","timestamp":"2026-01-01T00:00:01Z","state":{"status":"active"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixture := fmt.Sprintf(`{"jobs":[{"id":"wake","status":"completed","source":"quota_resume","activeSessionId":"a","sessionId":"s","sessionFile":%q,"cwd":"/","label":"quota-resume","prompt":"resume marker","schedule":{"kind":"once","expression":"at 2026-01-01T01:00:00.000Z"},"createdAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-01T01:00:01.000Z","lastRunAt":"2026-01-01T01:00:00.000Z","lastError":"wake failed","runCount":1}],"dispatches":[]}`, session)
	artifact := filepath.Join(root, "session-artifacts", "s", core.SessionScheduledJobsFilename)
	if err := os.MkdirAll(filepath.Dir(artifact), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	catalog := PassiveCatalog{AgentDir: root}
	rows, err := catalog.Rows(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	got, err := json.Marshal(rows[0].Job)
	if err != nil {
		t.Fatal(err)
	}
	var expected struct {
		Jobs []json.RawMessage `json:"jobs"`
	}
	if err := json.Unmarshal([]byte(fixture), &expected); err != nil {
		t.Fatal(err)
	}
	var gotObject, wantObject map[string]any
	if err := json.Unmarshal(got, &gotObject); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(expected.Jobs[0], &wantObject); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotObject, wantObject) {
		t.Fatalf("got %s, want %s", got, expected.Jobs[0])
	}
	after, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != fixture {
		t.Fatal("passive listing changed the persisted artifact")
	}
}
