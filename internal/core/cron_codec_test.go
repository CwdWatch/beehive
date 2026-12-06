package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRlmHeartbeatHostResponseJSON(t *testing.T) {
	interval := uint64(60000)
	followUp := DeliveryModeFollowUp
	fixtures := []struct {
		name string
		job  AgentCronJob
		want string
	}{
		{"missing optional fields", AgentCronJob{ID: "one", Status: JobStatusActive, Prompt: "check", Schedule: AgentCronSchedule{Kind: ScheduleKindCron, Expression: "0 * * * *"}, CreatedAt: "created", UpdatedAt: "updated"}, `{"id":"one","status":"active","label":null,"delivery_mode":"steer","instruction":"check","schedule":{"kind":"cron","expression":"0 * * * *"},"created_at":"created","updated_at":"updated","next_run_at":null,"last_run_at":null,"last_error":null,"run_count":0}`},
		{"populated fields", AgentCronJob{ID: "two", Status: JobStatusPaused, Label: stringPtr("label"), DeliveryMode: &followUp, Prompt: "inspect", Schedule: AgentCronSchedule{Kind: ScheduleKindInterval, Expression: "every 1m", IntervalMs: &interval}, CreatedAt: "created", UpdatedAt: "updated", NextRunAt: stringPtr("next"), LastRunAt: stringPtr("last"), LastError: stringPtr("failure"), RunCount: 3}, `{"id":"two","status":"paused","label":"label","delivery_mode":"follow_up","instruction":"inspect","schedule":{"kind":"interval","expression":"every 1m","intervalMs":60000},"created_at":"created","updated_at":"updated","next_run_at":"next","last_run_at":"last","last_error":"failure","run_count":3}`},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			actual, err := json.Marshal(RlmHeartbeatHostResponse(fixture.job))
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal(actual, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(fixture.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %s, want %s", actual, fixture.want)
			}
		})
	}
}
