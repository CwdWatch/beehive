package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestCronCatalogListsAllWorkerSessionJobs(t *testing.T) {
	dir := t.TempDir()
	jobs := []core.AgentCronJob{
		{ID: "root-job", Status: core.JobStatusActive, ActiveSessionID: "root", SessionID: "saved-root", SessionFile: "/root.jsonl", Cwd: "/root", Prompt: "root", Schedule: core.AgentCronSchedule{Kind: core.ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
		{ID: "child-job", Status: core.JobStatusPaused, ActiveSessionID: "child", SessionID: "saved-child", SessionFile: "/child.jsonl", Cwd: "/child", Prompt: "child", Schedule: core.AgentCronSchedule{Kind: core.ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
	}
	store := core.NewSessionArtifactCronJobStore()
	for _, job := range jobs {
		store.RegisterSessionArtifact(job.SessionID, filepath.Join(dir, "session-artifacts", job.SessionID))
	}
	if err := store.WriteJobsSessionArtifacts(jobs); err != nil {
		t.Fatal(err)
	}
	worker := NewResidentWorker("worker", WorkerDescriptor{Lifecycle: "ready", RootActiveSessionID: "root"}, "")
	registry := NewSessionRegistry()
	registry.Insert(worker)
	supervisor := &Supervisor{registry: registry, passiveCatalog: &PassiveCatalog{AgentDir: dir}, subscribers: NewSessionSubscribers()}
	epoch := worker.BeginConnection()
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	t.Cleanup(func() { supervisor.NoteWorkerConnectionLost(context.Background(), worker, epoch) })
	if err := supervisor.InstallAuthenticatedWorkerConnection(context.Background(), worker, epoch, server, types.NewPrivateFrameReader(server, types.DefaultPrivateFrameLimits), false); err != nil {
		t.Fatal(err)
	}
	worker.Transition(SessionCreated)
	workerResult := make(chan error, 1)
	go func() {
		frame, ok, err := types.NewPrivateFrameReader(client, types.DefaultPrivateFrameLimits).ReadFrame()
		if err != nil || !ok {
			workerResult <- fmt.Errorf("read frame: %v", err)
			return
		}
		var header struct {
			RequestID string `json:"requestId"`
		}
		var payload map[string]any
		if err = json.Unmarshal(frame.Header, &header); err == nil {
			err = json.Unmarshal(frame.Payload, &payload)
		}
		if err != nil {
			workerResult <- err
			return
		}
		var selector *string
		if value, ok := payload["activeSessionId"].(string); ok {
			selector = &value
		}
		saved, err := store.List()
		if err != nil {
			workerResult <- err
			return
		}
		selected := make([]core.AgentCronJob, 0)
		for _, job := range saved {
			if scheduledJobSelected(job, true, selector) {
				selected = append(selected, job)
			}
		}
		responseHeader, _ := json.Marshal(map[string]any{"outboundType": "response", "requestId": header.RequestID, "ok": true})
		responsePayload, _ := json.Marshal(map[string]any{"id": header.RequestID, "command": "cron_list", "success": true, "data": map[string]any{"jobs": selected}})
		encoded, err := types.EncodePrivateFrame(responseHeader, responsePayload, types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = client.Write(encoded)
		}
		workerResult <- err
	}()
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "request", Type: "cron_list", Command: json.RawMessage(`{}`)}}
	result, handled := supervisor.executeScheduleClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("result=%+v handled=%v", result, handled)
	}
	if err := <-workerResult; err != nil {
		t.Fatal(err)
	}
	var response struct {
		Data struct {
			Jobs []core.AgentCronJob `json:"jobs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	want, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(response.Data.Jobs, want) {
		t.Fatalf("jobs=%+v want %+v", response.Data.Jobs, want)
	}
}

func TestCronCancelFindsChildJobInWorkerCatalog(t *testing.T) {
	dir := t.TempDir()
	worker := NewResidentWorker("worker", WorkerDescriptor{Lifecycle: "ready", RootActiveSessionID: "root"}, "")
	registry := NewSessionRegistry()
	registry.Insert(worker)
	supervisor := &Supervisor{registry: registry, options: SupervisorOptions{AgentDir: dir}, subscribers: NewSessionSubscribers()}
	epoch := worker.BeginConnection()
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	t.Cleanup(func() { supervisor.NoteWorkerConnectionLost(context.Background(), worker, epoch) })
	if err := supervisor.InstallAuthenticatedWorkerConnection(context.Background(), worker, epoch, server, types.NewPrivateFrameReader(server, types.DefaultPrivateFrameLimits), false); err != nil {
		t.Fatal(err)
	}
	worker.Transition(SessionCreated)
	workerResult := make(chan error, 1)
	go func() {
		reader := types.NewPrivateFrameReader(client, types.DefaultPrivateFrameLimits)
		for i := 0; i < 2; i++ {
			frame, ok, err := reader.ReadFrame()
			if err != nil || !ok {
				workerResult <- fmt.Errorf("read frame: %v", err)
				return
			}
			var header struct {
				RequestID   string `json:"requestId"`
				CommandType string `json:"commandType"`
			}
			var payload map[string]any
			if err = json.Unmarshal(frame.Header, &header); err == nil {
				err = json.Unmarshal(frame.Payload, &payload)
			}
			if err != nil {
				workerResult <- err
				return
			}
			var data any
			if i == 0 {
				jobs := []core.AgentCronJob{}
				if _, selected := payload["activeSessionId"]; !selected {
					jobs = append(jobs, core.AgentCronJob{ID: "child-job", ActiveSessionID: "child", Status: core.JobStatusActive})
				}
				data = map[string]any{"jobs": jobs}
			} else {
				if header.CommandType != "cron_cancel" || payload["jobId"] != "child-job" {
					workerResult <- fmt.Errorf("unexpected cancel: %s", frame.Payload)
					return
				}
				data = map[string]any{"job": map[string]any{"id": "child-job"}}
			}
			responseHeader, _ := json.Marshal(map[string]any{"outboundType": "response", "requestId": header.RequestID, "ok": true})
			responsePayload, _ := json.Marshal(map[string]any{"id": header.RequestID, "command": header.CommandType, "success": true, "data": data})
			encoded, err := types.EncodePrivateFrame(responseHeader, responsePayload, types.DefaultPrivateFrameLimits)
			if err == nil {
				_, err = client.Write(encoded)
			}
			if err != nil {
				workerResult <- err
				return
			}
		}
		workerResult <- nil
	}()
	stopUpdates, updatesDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(updatesDone)
		for {
			select {
			case <-stopUpdates:
				return
			default:
				_ = worker.UpdateDescriptor(func(d *WorkerDescriptor) error { d.ConsecutiveFailures++; return nil }, func(string, WorkerDescriptor) error { return nil })
			}
		}
	}()
	defer func() { close(stopUpdates); <-updatesDone }()
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "request", Type: "cron_cancel", Command: json.RawMessage(`{"jobId":"child-job"}`)}}
	result, handled := supervisor.executeScheduleClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("result=%+v handled=%v", result, handled)
	}
	var response struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success {
		t.Fatalf("cancel failed: %s", response.Error)
	}
	if err := <-workerResult; err != nil {
		t.Fatal(err)
	}
}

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

func TestFamilyRosterUsesAuthoritativeRowsIncludingPassiveDescendants(t *testing.T) {
	requester := NewResidentWorker("requester", WorkerDescriptor{AuthenticationToken: "request-token", RootActiveSessionID: "root-active"}, "")
	supervisor := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster(), sessionBindings: newSessionBindingTable()}
	supervisor.registry.Insert(requester)
	file, sid := "/child.jsonl", "child-session"
	supervisor.sessionBindings.record("old-active", &sid, &file)
	supervisor.sessionBindings.record("new-active", &sid, &file)
	workerID := "requester"
	supervisor.roster.WriteSummary(json.RawMessage(`{"activeSessionId":"root-active","sessionId":"root","runtimeKind":"top-level"}`), &workerID, nil)
	for _, row := range []string{
		`{"id":"child","sessionId":"child-session","sessionFile":"/child.jsonl","runtimeKind":"subagent","parentSessionId":"root"}`,
		`{"id":"grandchild","sessionId":"grandchild-session","runtimeKind":"subagent","parentSessionId":"child-session"}`,
		`{"id":"unrelated","sessionId":"unrelated-session","runtimeKind":"subagent","parentSessionId":"elsewhere"}`,
	} {
		supervisor.roster.WriteSummary(json.RawMessage(row), nil, nil)
	}
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "id", Type: "list_agent_peers", Command: json.RawMessage(`{"workerToken":"request-token","view":"family_roster"}`)}}
	result, handled := supervisor.listAgentPeers(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("unexpected response: %#v", result)
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Sessions []any `json:"sessions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || len(response.Data.Sessions) != 3 {
		t.Fatalf("unexpected family roster: %#v", response)
	}
	foundAlias := false
	for _, raw := range response.Data.Sessions {
		row := raw.(map[string]any)
		if row["sessionId"] == "child-session" {
			aliases, _ := row["aliases"].([]any)
			for _, alias := range aliases {
				if alias == "old-active" {
					foundAlias = true
				}
			}
		}
	}
	if !foundAlias {
		t.Fatal("historical active ID missing from roster")
	}
	id := FamilyIdentityFromSummary(map[string]any{"sessionId": "root", "runtimeKind": "top-level"}, "root-active")
	depths := descendantDepths(response.Data.Sessions, id)
	if depths["child"] != 1 || depths["grandchild"] != 2 {
		t.Fatalf("unexpected descendant depths: %#v", depths)
	}
}

func TestListAgentPeersExcludesStaleWorkerInstanceSnapshot(t *testing.T) {
	currentInstance := "peer-current"
	requester := NewResidentWorker("requester", WorkerDescriptor{AuthenticationToken: "request-token", Lifecycle: "ready", RootActiveSessionID: "request-active"}, "")
	requester.route.Connected = true
	requester.route.SessionReady = true
	peer := NewResidentWorker("peer", WorkerDescriptor{Lifecycle: "ready", RootActiveSessionID: "peer-active", WorkerInstanceID: &currentInstance}, "")
	peer.route.Connected = true
	peer.route.SessionReady = true
	supervisor := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster(), lastPublishedRoster: map[string]json.RawMessage{}}
	supervisor.registry.Insert(requester)
	supervisor.registry.Insert(peer)
	staleRow, err := json.Marshal(map[string]any{"workerId": "peer", "summary": map[string]any{
		"activeSessionId": "peer-active", "sessionId": "peer-session", "workerInstanceId": "peer-old",
	}})
	if err != nil {
		t.Fatal(err)
	}
	var stale struct {
		Summary json.RawMessage `json:"summary"`
	}
	if err := json.Unmarshal(staleRow, &stale); err != nil {
		t.Fatal(err)
	}
	workerID := "peer"
	supervisor.roster.WriteSummary(stale.Summary, &workerID, nil)
	payload := json.RawMessage(`{"workerToken":"request-token"}`)
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "id", Type: "list_agent_peers", Command: payload}}
	result, handled := supervisor.listAgentPeers(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("expected one response; handled=%v frames=%d", handled, len(result.Frames))
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Peers []map[string]any `json:"peers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || len(response.Data.Peers) != 0 {
		t.Fatalf("stale roster row was exposed: %+v", response)
	}
}

func TestListAgentPeersUsesTypedPeerProjection(t *testing.T) {
	requester := NewResidentWorker("requester", WorkerDescriptor{AuthenticationToken: "request-token", Lifecycle: "ready", RootActiveSessionID: "request-active"}, "")
	requester.route.Connected = true
	requester.route.SessionReady = true
	peer := NewResidentWorker("peer", WorkerDescriptor{Lifecycle: "ready", RootActiveSessionID: "peer-active"}, "")
	peer.route.Connected = true
	peer.route.SessionReady = true
	supervisor := &Supervisor{registry: NewSessionRegistry(), roster: NewAgentRoster(), lastPublishedRoster: map[string]json.RawMessage{}}
	supervisor.registry.Insert(requester)
	supervisor.registry.Insert(peer)
	row, err := json.Marshal(map[string]any{"workerId": "peer", "summary": map[string]any{
		"activeSessionId": "peer-active", "sessionId": "peer-session", "runtimeKind": 7, "cwd": false,
		"isStreaming": "invalid", "unfinishedActionCount": -1, "sessionName": 4,
		"sessionFile": 9, "rosterStatus": 12,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var published struct {
		Summary json.RawMessage `json:"summary"`
	}
	if err := json.Unmarshal(row, &published); err != nil {
		t.Fatal(err)
	}
	workerID := "peer"
	supervisor.roster.WriteSummary(published.Summary, &workerID, nil)
	// The publication cache can lag the authoritative roster.
	supervisor.lastPublishedRoster["peer-agent"] = json.RawMessage(`{"workerId":"peer","summary":{"activeSessionId":"old"}}`)
	payload := json.RawMessage(`{"workerToken":"request-token"}`)
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "id", Type: "list_agent_peers", Command: payload}}
	result, handled := supervisor.listAgentPeers(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("expected one response; handled=%v frames=%d", handled, len(result.Frames))
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Peers []map[string]any `json:"peers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || len(response.Data.Peers) != 1 {
		t.Fatalf("unexpected peer response: %+v", response)
	}
	got := response.Data.Peers[0]
	if got["activeSessionId"] != "peer-active" || got["sessionId"] != "peer-session" || got["runtimeKind"] != "top-level" || got["cwd"] != "" || got["isStreaming"] != false || got["unfinishedActionCount"] != float64(0) || got["status"] != "idle" {
		t.Fatalf("malformed summary values escaped peer projection: %#v", got)
	}
	if _, ok := got["sessionName"]; ok {
		t.Fatalf("non-string session name was projected: %#v", got)
	}
	if _, ok := got["sessionPath"]; ok {
		t.Fatalf("non-string session file was projected: %#v", got)
	}
}

func TestListAgentPeersRejectsNegativeThresholdOnCommandPath(t *testing.T) {
	requester := NewResidentWorker("requester", WorkerDescriptor{AuthenticationToken: "request-token"}, "")
	supervisor := &Supervisor{registry: NewSessionRegistry()}
	supervisor.registry.Insert(requester)
	payload := json.RawMessage(`{"workerToken":"request-token","view":"context_health","minToolPercent":-1}`)
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "id", Type: "list_agent_peers", Command: payload}}
	result, handled := supervisor.listAgentPeers(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("expected one failure response; handled=%v frames=%d", handled, len(result.Frames))
	}
	var response struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if response.Success || response.Error != "minToolPercent must be a finite nonnegative number" {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestScheduleMutationForwardsReboundSavedSessionSuccess(t *testing.T) {
	sessionID, sessionFile := "durable", filepath.Join(t.TempDir(), "session.jsonl")
	bindings := newSessionBindingTable()
	bindings.record("old-active", &sessionID, &sessionFile)
	bindings.record("current-active", &sessionID, &sessionFile)
	worker := NewResidentWorker("current-active", WorkerDescriptor{WorkerID: "current-active", RootActiveSessionID: "current-active", RootSessionID: &sessionID, SessionFile: sessionFile}, "")
	registry := NewSessionRegistry()
	registry.Insert(worker)
	supervisor := &Supervisor{registry: registry, sessionBindings: bindings, subscribers: NewSessionSubscribers()}
	epoch := worker.BeginConnection()
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	t.Cleanup(func() { supervisor.NoteWorkerConnectionLost(context.Background(), worker, epoch) })
	if err := supervisor.InstallAuthenticatedWorkerConnection(context.Background(), worker, epoch, server, types.NewPrivateFrameReader(server, types.DefaultPrivateFrameLimits), false); err != nil {
		t.Fatal(err)
	}
	worker.Transition(SessionCreated)
	workerResult := make(chan error, 1)
	go func() {
		reader := types.NewPrivateFrameReader(client, types.DefaultPrivateFrameLimits)
		frame, ok, err := reader.ReadFrame()
		if err != nil {
			workerResult <- err
			return
		}
		if !ok {
			workerResult <- fmt.Errorf("missing worker request")
			return
		}
		var header struct {
			RequestID   string `json:"requestId"`
			CommandType string `json:"commandType"`
		}
		if err = json.Unmarshal(frame.Header, &header); err != nil {
			workerResult <- err
			return
		}
		var payload map[string]any
		if err = json.Unmarshal(frame.Payload, &payload); err != nil {
			workerResult <- err
			return
		}
		if header.RequestID == "" || header.CommandType != "cron_add" || payload["activeSessionId"] != "current-active" || payload["prompt"] != "work" {
			workerResult <- fmt.Errorf("unexpected worker request: %s %s", frame.Header, frame.Payload)
			return
		}
		responseHeader, _ := json.Marshal(map[string]any{"outboundType": "response", "requestId": header.RequestID, "ok": true})
		responsePayload, _ := json.Marshal(map[string]any{"id": header.RequestID, "command": "cron_add", "success": true, "data": map[string]any{"job": map[string]any{"id": "job-1"}}})
		encoded, err := types.EncodePrivateFrame(responseHeader, responsePayload, types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = client.Write(encoded)
		}
		workerResult <- err
	}()
	payload := json.RawMessage(`{"type":"cron_add","activeSessionId":"old-active","prompt":"work","schedule":"every 5m"}`)
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "client-request", Type: "cron_add", Command: payload}, command: DaemonCommand{Type: "cron_add", Payload: payload}, connection: &clientConnection{attached: NewClientSubscriptions("client", 4)}, clientID: "client"}
	result, handled := supervisor.executeScheduleClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("result = %#v, handled = %v", result, handled)
	}
	var got map[string]any
	if err := json.Unmarshal(result.Frames[0], &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"type": "response", "id": "client-request", "command": "cron_add", "success": true, "data": map[string]any{"job": map[string]any{"id": "job-1"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %#v, want %#v", got, want)
	}
	if err := <-workerResult; err != nil {
		t.Fatal(err)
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
	supervisor := &Supervisor{
		options: SupervisorOptions{AgentDir: agentDir},
		events:  make(chan json.RawMessage, 1),
	}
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
	select {
	case event := <-supervisor.events:
		if string(event) != `{"type":"heartbeats_changed"}` {
			t.Fatalf("unexpected catalog event: %s", event)
		}
	default:
		t.Fatal("passive heartbeat mutation did not notify connected clients")
	}
}

func TestHeartbeatCatalogServesCurrentWorkerSnapshot(t *testing.T) {
	dir := t.TempDir()
	registry := NewSessionRegistry()
	worker := NewResidentWorker("worker", WorkerDescriptor{RootActiveSessionID: "active", Lifecycle: "ready"}, "")
	worker.route.Connected = true
	registry.Insert(worker)
	worker.StoreHeartbeatSnapshot([]json.RawMessage{json.RawMessage(`{"job":{"id":"cached"}}`)}, 0)
	supervisor := &Supervisor{registry: registry, passiveCatalog: &PassiveCatalog{AgentDir: dir}}
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "list", Type: "heartbeats_list", Command: json.RawMessage(`{}`)}}
	result, handled := supervisor.executeScheduleClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatal("missing catalog response")
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Heartbeats []struct {
				Job struct {
					ID string `json:"id"`
				} `json:"job"`
			} `json:"heartbeats"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || len(response.Data.Heartbeats) != 1 || response.Data.Heartbeats[0].Job.ID != "cached" {
		t.Fatalf("cached catalog not served without worker connection: %s", result.Frames[0])
	}
	worker.InvalidateHeartbeatSnapshot()
	worker.StoreHeartbeatSnapshot([]json.RawMessage{json.RawMessage(`{"job":{"id":"old"}}`)}, 0)
	if worker.HeartbeatSnapshot() != nil {
		t.Fatal("in-flight stale reply resurrected the invalidated snapshot")
	}
}

func TestCronCatalogFiltersTheSameWorkerSnapshotForEachCaller(t *testing.T) {
	registry := NewSessionRegistry()
	worker := NewResidentWorker("worker", WorkerDescriptor{RootActiveSessionID: "active", Lifecycle: "ready"}, "")
	worker.route.Connected = true
	registry.Insert(worker)
	worker.StoreCronSnapshot([]core.AgentCronJob{{ID: "active", Status: core.JobStatusActive}, {ID: "cancelled", Status: core.JobStatusCancelled}}, 0)
	supervisor := &Supervisor{registry: registry, passiveCatalog: &PassiveCatalog{AgentDir: t.TempDir()}}
	for _, tc := range []struct {
		payload string
		want    int
	}{{`{}`, 1}, {`{"includeInactive":true}`, 2}} {
		request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "list", Type: "cron_list", Command: json.RawMessage(tc.payload)}}
		result, handled := supervisor.executeScheduleClientCommand(request)
		if !handled || len(result.Frames) != 1 {
			t.Fatal("missing catalog response")
		}
		var response struct {
			Success bool `json:"success"`
			Data    struct {
				Jobs []core.AgentCronJob `json:"jobs"`
			} `json:"data"`
		}
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatal(err)
		}
		if !response.Success || len(response.Data.Jobs) != tc.want {
			t.Fatalf("cron_list %s: expected %d jobs, got %s", tc.payload, tc.want, result.Frames[0])
		}
	}
	worker.InvalidateHeartbeatSnapshot()
	worker.StoreCronSnapshot([]core.AgentCronJob{{ID: "stale"}}, 0)
	if worker.CronSnapshot() != nil {
		t.Fatal("late cron response restored a stale snapshot")
	}
}

func TestSupervisorCatalogLeavesLiveOwnedJobToWorker(t *testing.T) {
	agentDir := t.TempDir()
	sessionFile := filepath.Join(agentDir, "session.jsonl")
	if err := os.WriteFile(sessionFile, []byte("session"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(agentDir, "alias.jsonl")
	if err := os.Symlink(sessionFile, alias); err != nil {
		t.Fatal(err)
	}
	store := core.NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("session", filepath.Join(agentDir, "session-artifacts", "session"))
	now := uint64(1_700_000_000_000)
	job, err := store.CreateHeartbeat(core.CreateAgentCronJobInput{ActiveSessionID: "active", SessionID: "session", SessionFile: alias, Cwd: agentDir, Prompt: "work", ScheduleText: "every 5m", Now: &now})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewSessionRegistry()
	registry.Insert(NewResidentWorker("worker", WorkerDescriptor{RootActiveSessionID: "active", SessionFile: sessionFile}, ""))
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: agentDir}, registry: registry}
	supervisor.passiveCatalog = &PassiveCatalog{AgentDir: agentDir}
	payload, _ := json.Marshal(map[string]any{"activeSessionId": "active", "jobId": job.ID, "action": "pause"})
	request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "id", Type: "heartbeat_manage", Command: payload}}
	if _, handled := supervisor.executePassiveHeartbeatManage(request); handled {
		t.Fatal("live-owned heartbeat was handled by passive store")
	}
	for command, field := range map[string]string{"cron_list": "jobs", "heartbeats_list": "heartbeats"} {
		request.envelope.Type = command
		request.envelope.Command = json.RawMessage(`{}`)
		result, handled := supervisor.executeScheduleClientCommand(request)
		if !handled || len(result.Frames) != 1 {
			t.Fatalf("%s: missing response", command)
		}
		var response struct {
			Success bool                         `json:"success"`
			Data    map[string][]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatal(err)
		}
		if !response.Success || len(response.Data[field]) != 0 {
			t.Fatalf("%s returned a live-owned job from disk: %s", command, result.Frames[0])
		}
	}
	request.envelope.Type = "cron_cancel"
	request.envelope.Command, _ = json.Marshal(map[string]any{"jobId": job.ID})
	if _, handled := supervisor.executeScheduleClientCommand(request); !handled {
		t.Fatal("cron_cancel was not handled")
	}
	jobs := ScanScheduledJobs(agentDir)
	if len(jobs) != 1 || jobs[0].Status != core.JobStatusActive {
		t.Fatalf("passive store changed live-owned job: %+v", jobs)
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

func TestScheduleCatalogFiltersInactivePassiveJobs(t *testing.T) {
	agentDir := t.TempDir()
	store := core.NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("session", filepath.Join(agentDir, "session-artifacts", "session"))
	now := uint64(1_700_000_000_000)
	job, err := store.CreateHeartbeat(core.CreateAgentCronJobInput{ActiveSessionID: "active", SessionID: "session", SessionFile: filepath.Join(agentDir, "session.jsonl"), Cwd: agentDir, Prompt: "work", ScheduleText: "every 5m", Now: &now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(job.ID, now); err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: agentDir}, registry: NewSessionRegistry()}
	supervisor.passiveCatalog = &PassiveCatalog{AgentDir: agentDir}
	for _, command := range []string{"cron_list", "heartbeats_list"} {
		request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "id", Type: command, Command: json.RawMessage(`{}`)}}
		result, handled := supervisor.executeScheduleClientCommand(request)
		if !handled || len(result.Frames) != 1 {
			t.Fatalf("%s: missing response", command)
		}
		var response struct {
			Success bool                         `json:"success"`
			Data    map[string][]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatal(err)
		}
		key := "jobs"
		if command == "heartbeats_list" {
			key = "heartbeats"
		}
		if !response.Success || len(response.Data[key]) != 0 {
			t.Fatalf("%s exposed inactive job: %s", command, result.Frames[0])
		}
	}
}

func TestScheduleCatalogReadsSharedPassiveSnapshot(t *testing.T) {
	root := t.TempDir()
	// The job exists only in the warmed snapshot, not in the artifact directory.
	source := "heartbeat"
	job := core.AgentCronJob{ID: "cached-job", Source: &source, Status: core.JobStatusActive}
	name := "Daily check"
	info := SessionInfo{Name: &name, FirstMessage: "Check open work"}
	catalog := &PassiveCatalog{AgentDir: root, snapshot: &passiveCatalogSnapshot{rows: []PassiveScheduledJob{{Job: job, Info: info}}, scannedAt: time.Now()}}
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: root}, registry: NewSessionRegistry(), passiveCatalog: catalog}
	for command, field := range map[string]string{"cron_list": "jobs", "heartbeats_list": "heartbeats"} {
		request := clientCommandContext{ctx: context.Background(), envelope: ParsedDaemonCommand{ID: "id", Type: command, Command: json.RawMessage(`{}`)}}
		result, handled := supervisor.executeScheduleClientCommand(request)
		if !handled || len(result.Frames) != 1 {
			t.Fatalf("%s: missing response", command)
		}
		var response struct {
			Success bool                         `json:"success"`
			Data    map[string][]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatal(err)
		}
		if !response.Success || len(response.Data[field]) != 1 {
			t.Fatalf("%s did not serve cached row: %s", command, result.Frames[0])
		}
		if command == "heartbeats_list" {
			var row struct {
				SessionName  string `json:"sessionName"`
				FirstMessage string `json:"firstMessage"`
			}
			if err := json.Unmarshal(response.Data[field][0], &row); err != nil {
				t.Fatal(err)
			}
			if row.SessionName != name || row.FirstMessage != info.FirstMessage {
				t.Fatalf("passive heartbeat lost session metadata: %s", response.Data[field][0])
			}
		}
	}
}
