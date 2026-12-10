package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func TestPassiveQuotaWakeCatalogState(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(root, "s.jsonl")
	sessionData := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}` + "\n" + `{"type":"session_state","id":"s","timestamp":"2026-01-01T00:00:01Z","state":{"status":"active"}}` + "\n"
	seedScheduledTranscript(t, root, sessionData)
	label, source, next := "quota-resume", "quota_resume", "2026-01-01T01:00:00.000Z"
	job := core.AgentCronJob{ID: "wake", Status: core.JobStatusActive, Source: &source, Label: &label, ActiveSessionID: "a", SessionID: "s", SessionFile: session, Cwd: "/", Prompt: "resume marker", Schedule: core.AgentCronSchedule{Kind: core.ScheduleKindOnce, Expression: "at " + next}, CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-01T00:00:00.000Z", NextRunAt: &next}
	completed := job
	completed.ID = "spent"
	completed.Status = core.JobStatusCompleted
	completed.NextRunAt = nil
	completed.RunCount = 1
	store := core.NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("s", filepath.Join(root, "session-artifacts", "s"))
	if err := store.WriteJobsSessionArtifacts([]core.AgentCronJob{job, completed}); err != nil {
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
	session := filepath.Join(root, "s.jsonl")
	seedScheduledTranscript(t, root, `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}`+"\n"+`{"type":"session_state","id":"s","timestamp":"2026-01-01T00:00:01Z","state":{"status":"active"}}`)
	fixture := fmt.Sprintf(`{"jobs":[{"id":"wake","status":"completed","source":"quota_resume","activeSessionId":"a","sessionId":"s","sessionFile":%q,"cwd":"/","label":"quota-resume","prompt":"resume marker","schedule":{"kind":"once","expression":"at 2026-01-01T01:00:00.000Z"},"createdAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-01T01:00:01.000Z","lastRunAt":"2026-01-01T01:00:00.000Z","lastError":"wake failed","runCount":1}],"dispatches":[]}`, session)
	var expected struct {
		Jobs []json.RawMessage `json:"jobs"`
	}
	if err := json.Unmarshal([]byte(fixture), &expected); err != nil {
		t.Fatal(err)
	}
	database, err := db.OpenHome(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO cron_jobs(session_id, id, position, payload) VALUES (?, ?, ?, ?)`, "s", "wake", 0, string(expected.Jobs[0])); err != nil {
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
	var after string
	if err := database.QueryRow(`SELECT payload FROM cron_jobs WHERE session_id = ?`, "s").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != string(expected.Jobs[0]) {
		t.Fatal("passive listing changed the persisted job")
	}
}

func seedScheduledTranscript(t *testing.T, home, data string) {
	t.Helper()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := store.Create(context.Background(), "s", lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), "s", lines[1:]...); err != nil {
		t.Fatal(err)
	}
}
