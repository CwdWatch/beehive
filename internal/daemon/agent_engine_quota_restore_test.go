package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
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
