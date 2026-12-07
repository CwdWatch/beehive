package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type quotaRestoreFixture struct {
	park                QuotaParkState
	createErr, writeErr error
	writes              int
}

func (f *quotaRestoreFixture) LatestQuotaPark(context.Context) (*QuotaParkState, error) {
	return &f.park, nil
}
func (f *quotaRestoreFixture) UpdateQuotaParkJob(context.Context, uint64, uint32, *string) error {
	f.writes++
	return f.writeErr
}
func (*quotaRestoreFixture) QuotaWakeActive(string) bool { return false }
func (*quotaRestoreFixture) QuotaWakeExists(string) bool { return false }
func (f *quotaRestoreFixture) CreateQuotaWake(context.Context, uint64) (string, error) {
	if f.createErr != nil {
		return "", f.createErr
	}
	return "replacement", nil
}

func TestRestoreQuotaParkKeepsFuturePauseAfterWakeRecoveryFailure(t *testing.T) {
	for _, tc := range []struct {
		name                string
		createErr, writeErr error
		job                 *string
	}{
		{name: "scheduler unavailable", createErr: errors.New("scheduler unavailable")},
		{name: "journal unavailable", writeErr: errors.New("journal unavailable"), job: new("replacement")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &quotaRestoreFixture{park: QuotaParkState{ParkCount: 2, ResumeAtMS: uint64(time.Now().Add(time.Hour).UnixMilli()), JobID: new("missing")}, createErr: tc.createErr, writeErr: tc.writeErr}
			engine := &AgentSessionEngine{}
			if err := engine.RestoreQuotaPark(context.Background(), fixture, fixture); err != nil {
				t.Fatal(err)
			}
			want := fixture.park
			want.JobID = tc.job
			if got := engine.QuotaPark(); !reflect.DeepEqual(got, &want) || fixture.writes != 1 {
				t.Fatalf("park=%+v writes=%d, want %+v and one write", got, fixture.writes, want)
			}
		})
	}
}

func TestCancelledBuildClearsRestoredQuotaPark(t *testing.T) {
	manager := core.InMemory(t.TempDir())
	resumeAt := uint64(time.Now().Add(time.Hour).UnixMilli())
	store := core.NewAgentCronJobStore(filepath.Join(t.TempDir(), "jobs.json"))
	job, err := store.Create(core.CreateAgentCronJobInput{ActiveSessionID: "active", SessionID: "session", SessionFile: filepath.Join(t.TempDir(), "session.jsonl"), Cwd: t.TempDir(), Prompt: core.QuotaResumeMarkerText, ScheduleText: "at " + ISOFromUnixMS(resumeAt)})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"resumeAt": core.FormatISO(int64(resumeAt)), "parkCount": 2, "jobId": job.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendCustomEntry(core.ProviderQuotaParkEntry, data); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{config: AgentEngineConfig{CronStore: &KernelCronWiring{Store: store}}}
	handles := &BuiltHandles{Goal: GoalRuntimeHandles{Session: manager}}
	engine.SetCoreSessionFactory(nil, func(context.Context, types.Model) (any, error) { return handles, nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine.SetSessionAdoptionHooks(nil, func(context.Context, any) error {
		if engine.QuotaPark() == nil {
			t.Fatal("quota park was not restored before cancellation")
		}
		cancel()
		return nil
	})
	if err := engine.EnsureCoreSessionAsync(ctx, types.Model{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("build error = %v, want context.Canceled", err)
	}
	if got := engine.QuotaPark(); got != nil {
		t.Fatalf("cancelled build left quota park: %+v", got)
	}
	if park := manager.LatestQuotaPark(); park == nil || park.JobID == nil || *park.JobID != job.ID || !engine.QuotaWakeActive(job.ID) {
		t.Fatalf("cancelled build changed durable park or wake: %+v", park)
	}
}

func TestAdoptBuiltSessionRestoresQuotaParkBeforePublishing(t *testing.T) {
	manager := core.InMemory(t.TempDir())
	resumeAt := uint64(time.Now().Add(time.Hour).UnixMilli())
	data, err := json.Marshal(map[string]any{"resumeAt": core.FormatISO(int64(resumeAt)), "parkCount": 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendCustomEntry(core.ProviderQuotaParkEntry, data); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{}
	engine.coreState.building = true
	handles := &BuiltHandles{Goal: GoalRuntimeHandles{Session: manager}}
	if err := engine.AdoptBuiltSession(context.Background(), handles); err != nil {
		t.Fatal(err)
	}
	want := &QuotaParkState{ParkCount: 2, ResumeAtMS: resumeAt}
	if got := engine.QuotaPark(); !reflect.DeepEqual(got, want) {
		t.Fatalf("park during adoption = %+v, want %+v", got, want)
	}
}
