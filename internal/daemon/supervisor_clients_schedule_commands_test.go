package daemon

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestContextHealthThresholdMustBeFiniteAndNonnegative(t *testing.T) {
	for _, value := range []float64{-1, math.Inf(1), math.Inf(-1), math.NaN()} {
		if validContextHealthThreshold(&value) {
			t.Errorf("threshold %v must be rejected", value)
		}
	}
	for _, value := range []float64{0, 30.5} {
		if !validContextHealthThreshold(&value) {
			t.Errorf("threshold %v must be accepted", value)
		}
	}
	if !validContextHealthThreshold(nil) {
		t.Fatal("omitted threshold must be accepted")
	}
}

func TestPeerSnapshotMustMatchCurrentWorkerInstance(t *testing.T) {
	instance := "current"
	if !sameWorkerInstance(map[string]any{}, &instance) {
		t.Fatal("legacy snapshot without an instance id should remain usable")
	}
	if !sameWorkerInstance(map[string]any{"workerInstanceId": "current"}, &instance) {
		t.Fatal("current worker snapshot should be usable")
	}
	if sameWorkerInstance(map[string]any{"workerInstanceId": "old"}, &instance) {
		t.Fatal("snapshot from replaced worker must be excluded")
	}
}

func TestScheduleCommandManagesPassiveHeartbeat(t *testing.T) {
	agentDir := t.TempDir()
	artifactDir := filepath.Join(agentDir, "session-artifacts", "session")
	store := core.NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("session-id", artifactDir)
	now := uint64(1_700_000_000_000)
	job, err := store.CreateHeartbeat(core.CreateAgentCronJobInput{ActiveSessionID: "active-id", SessionID: "session-id", SessionFile: filepath.Join(agentDir, "session.jsonl"), Cwd: agentDir, Prompt: "work", ScheduleText: "every 5m", Now: &now})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"type": "heartbeat_manage", "activeSessionId": "active-id", "jobId": job.ID, "action": "pause"})
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: agentDir}}
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "request-id", Type: "heartbeat_manage", Command: payload}}
	result, handled := supervisor.executePassiveHeartbeatManage(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("expected one handled response, got handled=%v frames=%d", handled, len(result.Frames))
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Heartbeat core.AgentCronJob `json:"heartbeat"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || response.Data.Heartbeat.ID != job.ID || response.Data.Heartbeat.Status != core.JobStatusPaused {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestScheduleMutationCommandsAreHandled(t *testing.T) {
	for _, commandType := range []string{"heartbeat_manage", "cron_add", "heartbeat_set"} {
		t.Run(commandType, func(t *testing.T) {
			payload, _ := json.Marshal(map[string]any{"type": commandType})
			supervisor := &Supervisor{}
			request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "request-id", Type: commandType, Command: payload}}
			result, handled := supervisor.executeScheduleClientCommand(request)
			if !handled || len(result.Frames) != 1 {
				t.Fatalf("command fell through: handled=%v frames=%d", handled, len(result.Frames))
			}
			var response struct {
				Success bool   `json:"success"`
				Error   string `json:"error"`
			}
			if err := json.Unmarshal(result.Frames[0], &response); err != nil {
				t.Fatal(err)
			}
			if response.Success || response.Error == "" {
				t.Fatalf("expected selector validation failure, got %+v", response)
			}
		})
	}
}
