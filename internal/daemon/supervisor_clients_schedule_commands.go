package daemon

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// isScheduleCommand reports whether this command belongs to this routing stage.
func isScheduleCommand(commandType string) bool {
	switch commandType {
	case "agent_messages_status", "list_agent_peers", "cron_list", "heartbeats_list", "cron_cancel", "heartbeat_manage", "cron_add", "heartbeat_set", "agent_messages_pause", "agent_messages_resume":
		return true
	default:
		return false
	}
}

// ScheduleCommand identifies scheduling, heartbeat, and agent-message controls.
func ScheduleCommand(commandType string) bool {
	switch commandType {
	case "agent_messages_status", "list_agent_peers", "cron_list", "heartbeats_list", "cron_cancel", "heartbeat_manage", "cron_add", "heartbeat_set", "agent_messages_pause", "agent_messages_resume":
		return true
	default:
		return false
	}
}

// executeScheduleClientCommand handles supervisor-side schedule catalogs and
// selector-less agent-message broadcasts. Addressed commands use the worker route.
func (s *Supervisor) executeScheduleClientCommand(request clientCommandContext) (ClientDispatchResult, bool) {
	command := request.envelope.Type
	var selector struct {
		ActiveSessionID *string `json:"activeSessionId"`
		IncludeInactive bool    `json:"includeInactive"`
	}
	_ = json.Unmarshal(request.envelope.Command, &selector)
	if (command == "agent_messages_status" || command == "agent_messages_pause" || command == "agent_messages_resume") && selector.ActiveSessionID == nil {
		var lines []json.RawMessage
		if command == "agent_messages_status" {
			lines, _ = s.HandleAgentMessagesStatusBroadcast(request.ctx, request.envelope.Command, request.clientID, request.envelope.ID)
		} else {
			lines, _ = s.HandleAgentMessagesPauseResumeBroadcast(request.ctx, request.envelope.Command, request.clientID, request.envelope.ID)
		}
		frames := make([][]byte, len(lines))
		for i, line := range lines {
			frames[i] = line
		}
		return ClientDispatchResult{Frames: frames}, true
	}
	if command == "heartbeat_manage" {
		if result, handled := s.executePassiveHeartbeatManage(request); handled {
			return result, true
		}
		return s.executeScheduledWorkerCommand(request)
	}
	if command == "cron_add" || command == "heartbeat_set" {
		return s.executeScheduledWorkerCommand(request)
	}
	if selector.ActiveSessionID != nil {
		return ClientDispatchResult{}, false
	}
	switch command {
	case "cron_list":
		jobs := make([]core.AgentCronJob, 0)
		for _, worker := range s.LiveWorkersInCreationOrder() {
			generation := worker.HeartbeatSnapshotGeneration()
			if snapshot := worker.CronSnapshot(); snapshot != nil {
				jobs = append(jobs, snapshot.Jobs...)
				continue
			}
			payload, _ := json.Marshal(map[string]any{"type": "cron_list", "includeInactive": true})
			reply, err := s.RouteCommandReady(request.ctx, worker, "cron_list", payload, 5*time.Second, ClientRequest)
			if err != nil {
				continue
			}
			response, err := reply.TypedResponse()
			if err != nil || !response.Success {
				continue
			}
			var data struct {
				Jobs []core.AgentCronJob `json:"jobs"`
			}
			raw, _ := json.Marshal(response.Data)
			if json.Unmarshal(raw, &data) != nil {
				data.Jobs = nil
			}
			worker.StoreCronSnapshot(data.Jobs, generation)
			jobs = append(jobs, data.Jobs...)
		}
		passive, err := s.passiveCatalog.Rows(request.ctx, selector.IncludeInactive)
		if err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, err.Error())}}, true
		}
		for _, row := range passive {
			if !s.jobHasResidentOwner(row.Job) {
				jobs = append(jobs, row.Job)
			}
		}
		seen := make(map[string]struct{}, len(jobs))
		unique := jobs[:0]
		for _, job := range jobs {
			if !selector.IncludeInactive && job.Status != core.JobStatusActive && job.Status != core.JobStatusPaused {
				continue
			}
			if _, ok := seen[job.ID]; ok {
				continue
			}
			seen[job.ID] = struct{}{}
			unique = append(unique, job)
		}
		jobs = unique
		SortCronJobs(jobs)
		return scheduleClientResponse(request, map[string]any{"jobs": jobs}), true
	case "heartbeats_list":
		rows := make([]json.RawMessage, 0)
		for _, worker := range s.LiveWorkersInCreationOrder() {
			generation := worker.HeartbeatSnapshotGeneration()
			if snapshot := worker.HeartbeatSnapshot(); snapshot != nil {
				rows = append(rows, snapshot.Rows...)
				continue
			}
			payload, _ := json.Marshal(map[string]any{"type": "heartbeats_list", "activeSessionId": worker.DescriptorSnapshot().RootActiveSessionID})
			reply, err := s.RouteCommandReady(request.ctx, worker, "heartbeats_list", payload, 5*time.Second, ClientRequest)
			var response DaemonResponse
			if err == nil {
				response, err = reply.TypedResponse()
			}
			if err != nil || !response.Success {
				if snapshot := worker.HeartbeatSnapshot(); snapshot != nil {
					rows = append(rows, snapshot.Rows...)
					continue
				}
				if err != nil {
					return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, err.Error())}}, true
				}
				return ClientDispatchResult{Frames: [][]byte{stampClientResponse(marshalDaemonResponse(response), request.envelope.ID, command)}}, true
			}
			var data struct {
				Heartbeats []json.RawMessage `json:"heartbeats"`
			}
			raw, _ := json.Marshal(response.Data)
			if json.Unmarshal(raw, &data) != nil {
				data.Heartbeats = nil
			}
			worker.StoreHeartbeatSnapshot(data.Heartbeats, generation)
			rows = append(rows, data.Heartbeats...)
		}
		passive, err := s.passiveCatalog.Rows(request.ctx, false)
		if err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, err.Error())}}, true
		}
		for _, item := range passive {
			job := item.Job
			if core.IsHeartbeatCronJob(job) && !s.jobHasResidentOwner(job) {
				entry := map[string]any{"job": job}
				if item.Info.Name != nil {
					entry["sessionName"] = *item.Info.Name
				}
				if item.Info.FirstMessage != "" {
					entry["firstMessage"] = item.Info.FirstMessage
				}
				row, _ := json.Marshal(entry)
				rows = append(rows, row)
			}
		}
		seen := make(map[string]struct{}, len(rows))
		unique := rows[:0]
		for _, row := range rows {
			var item struct {
				Job struct {
					ID string `json:"id"`
				} `json:"job"`
			}
			if json.Unmarshal(row, &item) != nil || item.Job.ID == "" {
				continue
			}
			if _, ok := seen[item.Job.ID]; ok {
				continue
			}
			seen[item.Job.ID] = struct{}{}
			unique = append(unique, row)
		}
		rows = unique
		return scheduleClientResponse(request, map[string]any{"heartbeats": rows}), true
	case "list_agent_peers":
		return s.listAgentPeers(request)
	case "cron_cancel":
		var cancel struct {
			JobID string `json:"jobId"`
		}
		_ = json.Unmarshal(request.envelope.Command, &cancel)
		for _, worker := range s.LiveWorkersInCreationOrder() {
			listing, _ := json.Marshal(map[string]any{"type": "cron_list", "includeInactive": true})
			listReply, listErr := s.RouteCommandReady(request.ctx, worker, "cron_list", listing, 5*time.Second, ClientRequest)
			if listErr != nil {
				continue
			}
			listResponse, listErr := listReply.TypedResponse()
			if listErr != nil || !listResponse.Success {
				continue
			}
			raw, _ := json.Marshal(listResponse.Data)
			var catalog struct {
				Jobs []core.AgentCronJob `json:"jobs"`
			}
			if json.Unmarshal(raw, &catalog) != nil {
				continue
			}
			owns := false
			for _, job := range catalog.Jobs {
				if job.ID == cancel.JobID {
					owns = true
					break
				}
			}
			if !owns {
				continue
			}
			payload, _ := json.Marshal(map[string]any{"type": "cron_cancel", "activeSessionId": worker.DescriptorSnapshot().RootActiveSessionID, "jobId": cancel.JobID})
			reply, err := s.RouteCommandReady(request.ctx, worker, "cron_cancel", payload, 5*time.Second, ClientRequest)
			if err != nil {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, err.Error())}}, true
			}
			response, err := reply.TypedResponse()
			if err != nil {
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, err.Error())}}, true
			}
			return ClientDispatchResult{Frames: [][]byte{stampClientResponse(marshalDaemonResponse(response), request.envelope.ID, command)}}, true
		}
		store, jobs := s.passiveCronStore()
		found := false
		for _, job := range jobs {
			if job.ID == cancel.JobID && !s.jobHasResidentOwner(job) {
				found = true
				break
			}
		}
		if !found {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, "No cron job found: "+cancel.JobID)}}, true
		}
		row, err := store.Cancel(cancel.JobID, core.NowMillis())
		if err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, err.Error())}}, true
		}
		if row == nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, command, "No cron job found: "+cancel.JobID)}}, true
		}
		s.BroadcastHeartbeatsChanged()
		return scheduleClientResponse(request, map[string]any{"job": row}), true
	default:
		return ClientDispatchResult{}, false
	}
}

func (s *Supervisor) executeScheduledWorkerCommand(request clientCommandContext) (ClientDispatchResult, bool) {
	selector, ok := ClientActiveSessionSelector(request.envelope.Command)
	if !ok {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, "activeSessionId is required")}}, true
	}
	resolution := s.ResolveClientRouteTarget(request.ctx, request.envelope.Command, selector, request.connection.attached)
	if resolution.Handled {
		if len(resolution.Frames) > 0 {
			return ClientDispatchResult{Frames: [][]byte{stampClientResponse(resolution.Frames[0], request.envelope.ID, request.envelope.Type)}}, true
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(request.envelope.ID, request.envelope.Type, true, nil, "")}}, true
	}
	if resolution.Error != "" {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, resolution.Error)}}, true
	}
	commandType, payload, err := ClientCommandPayload(request.envelope.Command, request.clientID)
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, err.Error())}}, true
	}
	if resolution.ReboundTo != "" {
		var ordered types.OrderedObject
		if json.Unmarshal(payload, &ordered) == nil {
			active, _ := json.Marshal(resolution.ReboundTo)
			ordered.Set("activeSessionId", active)
			payload, _ = json.Marshal(ordered)
		}
	}
	reply, err := s.RouteCommandReady(request.ctx, resolution.Worker, commandType, payload, time.Duration(ClientRouteTimeout(request.command))*time.Millisecond, ClientRequest)
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, err.Error())}}, true
	}
	response, err := reply.TypedResponse()
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, err.Error())}}, true
	}
	var promote bool
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(request.envelope.Command, &fields)
	_ = json.Unmarshal(fields["promoteOwnedSession"], &promote)
	if promote && response.Success && (request.envelope.Type == "cron_add" || request.envelope.Type == "heartbeat_set") {
		promotion := s.promoteLiveOwnedSession(request)
		if len(promotion.Frames) > 0 {
			var result struct {
				Success bool   `json:"success"`
				Error   string `json:"error"`
			}
			if json.Unmarshal(promotion.Frames[0], &result) == nil && !result.Success {
				return promotion, true
			}
		}
	}
	return ClientDispatchResult{Frames: [][]byte{stampClientResponse(marshalDaemonResponse(response), request.envelope.ID, request.envelope.Type)}}, true
}

func scheduleClientResponse(request clientCommandContext, data any) ClientDispatchResult {
	return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(request.envelope.ID, request.envelope.Type, true, data, "")}}
}

func (s *Supervisor) jobHasResidentOwner(job core.AgentCronJob) bool {
	return job.SessionFile != "" && s.registry != nil && s.registry.FindBySessionFile(job.SessionFile) != nil
}

func (s *Supervisor) passiveCronStore() (*core.AgentCronJobStore, []core.AgentCronJob) {
	store := core.NewSessionArtifactCronJobStore()
	jobs := make([]core.AgentCronJob, 0)
	root := filepath.Join(s.options.AgentDir, "session-artifacts")
	partitions, err := os.ReadDir(root)
	if err != nil {
		return store, jobs
	}
	for _, partition := range partitions {
		if !partition.IsDir() {
			continue
		}
		for _, path := range ScheduledJobFiles(filepath.Join(root, partition.Name())) {
			rows := readScheduledJobsArtifact(path)
			jobs = append(jobs, rows...)
			for _, job := range rows {
				if job.SessionID != "" {
					store.RegisterSessionArtifact(job.SessionID, filepath.Dir(path))
				}
			}
		}
	}
	return store, jobs
}

func (s *Supervisor) executePassiveHeartbeatManage(request clientCommandContext) (ClientDispatchResult, bool) {
	var command struct {
		ActiveSessionID string          `json:"activeSessionId"`
		JobID           string          `json:"jobId"`
		Action          string          `json:"action"`
		Edit            json.RawMessage `json:"edit"`
	}
	if json.Unmarshal(request.envelope.Command, &command) != nil || command.JobID == "" {
		return ClientDispatchResult{}, false
	}
	store, jobs := s.passiveCronStore()
	found := false
	for _, job := range jobs {
		if job.ID == command.JobID && core.IsHeartbeatCronJob(job) && job.ActiveSessionID == command.ActiveSessionID {
			if s.jobHasResidentOwner(job) {
				return ClientDispatchResult{}, false
			}
			found = true
			break
		}
	}
	if !found {
		return ClientDispatchResult{}, false
	}
	var row *core.AgentCronJob
	var err error
	switch command.Action {
	case "pause":
		row, err = store.ManageHeartbeat(command.ActiveSessionID, command.JobID, core.HeartbeatManagementPause, core.NowMillis())
	case "stop":
		row, err = store.ManageHeartbeat(command.ActiveSessionID, command.JobID, core.HeartbeatManagementStop, core.NowMillis())
	case "edit":
		edit, parseErr := ParseHeartbeatEdit(command.Edit)
		if parseErr != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, parseErr.Error())}}, true
		}
		row, err = store.EditHeartbeat(command.ActiveSessionID, command.JobID, edit, core.NowMillis())
	default:
		row, err = store.ManageHeartbeat(command.ActiveSessionID, command.JobID, core.HeartbeatManagementResume, core.NowMillis())
	}
	if err != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, err.Error())}}, true
	}
	if row == nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, "No heartbeat found")}}, true
	}
	s.BroadcastHeartbeatsChanged()
	return scheduleClientResponse(request, map[string]any{"heartbeat": row}), true
}

func sameWorkerInstance(summary map[string]any, instance *string) bool {
	value, ok := summary["workerInstanceId"].(string)
	return !ok || instance != nil && value == *instance
}

func sameWorkerInstanceExact(summary map[string]any, instance *string) bool {
	value, ok := summary["workerInstanceId"].(string)
	return ok == (instance != nil) && (!ok || value == *instance)
}

func validContextHealthThreshold(value *float64) bool {
	return value == nil || !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0
}

func (s *Supervisor) listAgentPeers(request clientCommandContext) (ClientDispatchResult, bool) {
	var cmd struct {
		WorkerToken      string   `json:"workerToken"`
		View             *string  `json:"view"`
		MinToolPercent   *float64 `json:"minToolPercent"`
		MinActiveSeconds *uint64  `json:"minActiveSeconds"`
	}
	if json.Unmarshal(request.envelope.Command, &cmd) != nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, "invalid command")}}, true
	}
	requester := s.registry.FindByToken(cmd.WorkerToken)
	if requester == nil {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, "Worker authentication failed")}}, true
	}
	contextHealth := cmd.View != nil && *cmd.View == "context_health"
	familyRoster := cmd.View != nil && *cmd.View == "family_roster"
	if cmd.View != nil && !contextHealth && !familyRoster || !contextHealth && (cmd.MinToolPercent != nil || cmd.MinActiveSeconds != nil) {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, "invalid list_agent_peers view or filters")}}, true
	}
	if !validContextHealthThreshold(cmd.MinToolPercent) {
		return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, "minToolPercent must be a finite nonnegative number")}}, true
	}
	requesterDescriptor := requester.DescriptorSnapshot()
	if familyRoster {
		s.pendingRegistrationSeedsMu.Lock()
		pending := append([]supervisorTrackedTask(nil), s.pendingRegistrationSeeds...)
		s.pendingRegistrationSeedsMu.Unlock()
		for _, task := range pending {
			select {
			case <-task.Done:
			case <-request.ctx.Done():
				return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, request.ctx.Err().Error())}}, true
			}
		}
		s.rosterMu.Lock()
		var entries []AgentRosterEntry
		if s.roster != nil {
			entries = s.roster.Entries()
		}
		s.rosterMu.Unlock()
		rows := make([]any, 0, len(entries))
		var identity *FamilyIdentity
		for _, entry := range entries {
			var row map[string]any
			if json.Unmarshal(entry.Summary, &row) != nil {
				continue
			}
			rows = append(rows, row)
			if observeRowID(row) == requesterDescriptor.RootActiveSessionID && entry.WorkerID != nil && *entry.WorkerID == requester.WorkerID && sameWorkerInstanceExact(row, requesterDescriptor.WorkerInstanceID) {
				id := FamilyIdentityFromSummary(row, requesterDescriptor.RootActiveSessionID)
				identity = &id
			}
		}
		if identity == nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(request.envelope.ID, request.envelope.Type, "Agent observe state is not ready for this session yet")}}, true
		}
		depths := descendantDepths(rows, *identity)
		family := make([]any, 0)
		for _, value := range rows {
			row := value.(map[string]any)
			active := observeRowID(row)
			if active == identity.ActiveSessionID || identity.relationshipToRow(row) != "" || depths[active] > 0 {
				if file := nonemptyString(row["sessionFile"]); file != "" && s.sessionBindings != nil {
					file = canonicalBindingPath(file)
					aliases := []string{}
					s.sessionBindings.mu.Lock()
					for id, binding := range s.sessionBindings.byActiveID {
						if binding.SessionFile != nil && *binding.SessionFile == file {
							aliases = append(aliases, id)
						}
					}
					s.sessionBindings.mu.Unlock()
					sort.Strings(aliases)
					row["aliases"] = aliases
				}
				family = append(family, row)
			}
		}
		return scheduleClientResponse(request, map[string]any{"sessions": family}), true
	}
	var caller *FamilyIdentity
	if contextHealth {
		s.rosterMu.Lock()
		var entry *AgentRosterEntry
		if s.roster != nil {
			entry = s.roster.ByActiveSessionID(requesterDescriptor.RootActiveSessionID)
		}
		s.rosterMu.Unlock()
		if entry != nil && entry.WorkerID != nil && *entry.WorkerID == requester.WorkerID {
			var summary map[string]any
			if json.Unmarshal(entry.Summary, &summary) == nil && sameWorkerInstanceExact(summary, requesterDescriptor.WorkerInstanceID) {
				identity := FamilyIdentityFromSummary(summary, requesterDescriptor.RootActiveSessionID)
				caller = &identity
			}
		}
	}
	query := contextHealthQuery{caller: caller, minToolPercent: cmd.MinToolPercent, minActiveSeconds: cmd.MinActiveSeconds, nowMS: NowMillis()}
	peers := make([]map[string]any, 0)
	for _, resident := range s.LiveWorkersInCreationOrder() {
		if resident.WorkerID == requester.WorkerID {
			continue
		}
		descriptor := resident.DescriptorSnapshot()
		if descriptor.RootActiveSessionID == "" {
			continue
		}
		s.rosterMu.Lock()
		var entry *AgentRosterEntry
		if s.roster != nil {
			entry = s.roster.ByActiveSessionID(descriptor.RootActiveSessionID)
		}
		s.rosterMu.Unlock()
		if entry == nil {
			continue
		}
		var summary map[string]any
		if json.Unmarshal(entry.Summary, &summary) != nil || !sameWorkerInstance(summary, descriptor.WorkerInstanceID) {
			continue
		}
		if contextHealth {
			if entry.WorkerID != nil && *entry.WorkerID == resident.WorkerID {
				if projected := query.project(summary); projected != nil {
					peers = append(peers, projected)
				}
			}
			continue
		}
		peers = append(peers, agentPeerSummary(summary))
	}
	key := "peers"
	if contextHealth {
		key = "agents"
	}
	return scheduleClientResponse(request, map[string]any{key: peers}), true
}
