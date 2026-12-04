package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// ScanScheduledJobs returns jobs from every session-artifact partition. Each
// partition may contain its own jobs file and one level of child partitions.
// Unreadable or malformed artifacts are ignored, matching the passive catalog's
// best-effort scan behavior.
func ScanScheduledJobs(agentDir string) []core.AgentCronJob {
	entries, err := os.ReadDir(filepath.Join(agentDir, "session-artifacts"))
	if err != nil {
		return nil
	}
	jobs := make([]core.AgentCronJob, 0)
	for _, partition := range entries {
		if !partition.IsDir() {
			continue
		}
		for _, path := range ScheduledJobFiles(filepath.Join(agentDir, "session-artifacts", partition.Name())) {
			jobs = append(jobs, readScheduledJobsArtifact(path)...)
		}
	}
	return jobs
}

// ScheduledJobFiles lists a partition's jobs file and jobs files in its direct
// children. Deeper traversal is deliberately excluded: artifact partitioning
// stores per-session and per-child directories at this depth.
func ScheduledJobFiles(partition string) []string {
	paths := []string{filepath.Join(partition, core.SessionScheduledJobsFilename)}
	children, err := os.ReadDir(partition)
	if err == nil {
		for _, child := range children {
			if child.IsDir() {
				paths = append(paths, filepath.Join(partition, child.Name(), core.SessionScheduledJobsFilename))
			}
		}
	}
	out := paths[:0]
	for _, path := range paths {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			out = append(out, path)
		}
	}
	return out
}

func readScheduledJobsArtifact(path string) []core.AgentCronJob {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var artifact struct {
		Jobs []core.AgentCronJob `json:"jobs"`
	}
	if json.Unmarshal(data, &artifact) != nil {
		return nil
	}
	return artifact.Jobs
}

// SortCronJobs orders jobs by next run time, with jobs lacking a next run last.
// Timestamp strings use the canonical ISO representation emitted by the store.
func SortCronJobs(jobs []core.AgentCronJob) {
	sort.SliceStable(jobs, func(i, j int) bool {
		left, right := jobs[i].NextRunAt, jobs[j].NextRunAt
		if left == nil {
			return false
		}
		if right == nil {
			return true
		}
		return *left < *right
	})
}

// PageCronJobs returns the requested offset/limit window and the next offset.
// A non-positive limit means all remaining rows; offsets outside the list clamp
// to its end. Returned jobs share no backing array with the input.
func PageCronJobs(jobs []core.AgentCronJob, offset, limit int) ([]core.AgentCronJob, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(jobs) {
		offset = len(jobs)
	}
	end := len(jobs)
	if limit > 0 && limit < end-offset {
		end = offset + limit
	}
	page := append([]core.AgentCronJob(nil), jobs[offset:end]...)
	return page, end
}

// SchedulingCatalogSource isolates supervisor/worker dependencies so catalog
// policy can be used before a concrete Supervisor routing API is available.
// Implementations return current worker rows and the passive artifact rows.
type SchedulingCatalogSource interface {
	WorkerCronJobs() ([][]core.AgentCronJob, error)
	PassiveCronJobs(includeInactive bool) ([]core.AgentCronJob, error)
	WorkerHeartbeats() ([][]json.RawMessage, error)
	PassiveHeartbeatRows() ([]json.RawMessage, error)
}

// SchedulingCatalog reads a merged view from its source. Mutation and routing
// callbacks belong to the composition layer, where live-worker ownership exists.
type SchedulingCatalog struct{ Source SchedulingCatalogSource }

// CronJobs merges worker and passive catalogs, deduplicates by job ID, applies
// the Rust catalog's active/paused default filter, and sorts by next run time.
func (c SchedulingCatalog) CronJobs(includeInactive bool) ([]core.AgentCronJob, error) {
	if c.Source == nil {
		return nil, fmt.Errorf("scheduling catalog source is required")
	}
	workers, err := c.Source.WorkerCronJobs()
	if err != nil {
		return nil, fmt.Errorf("list worker cron jobs: %w", err)
	}
	passive, err := c.Source.PassiveCronJobs(includeInactive)
	if err != nil {
		return nil, fmt.Errorf("list passive cron jobs: %w", err)
	}
	seen := make(map[string]struct{})
	jobs := make([]core.AgentCronJob, 0)
	add := func(job core.AgentCronJob) {
		if !includeInactive && job.Status != core.JobStatusActive && job.Status != core.JobStatusPaused {
			return
		}
		if _, ok := seen[job.ID]; ok {
			return
		}
		seen[job.ID] = struct{}{}
		jobs = append(jobs, job)
	}
	for _, rows := range workers {
		for _, job := range rows {
			add(job)
		}
	}
	for _, job := range passive {
		add(job)
	}
	SortCronJobs(jobs)
	return jobs, nil
}

// Heartbeats merges worker-provided JSON rows and passive heartbeat rows by
// nested job.id. A worker failure is surfaced rather than returning a partial
// catalog, allowing callers to preserve their last-known view.
func (c SchedulingCatalog) Heartbeats() ([]json.RawMessage, error) {
	if c.Source == nil {
		return nil, fmt.Errorf("scheduling catalog source is required")
	}
	workers, err := c.Source.WorkerHeartbeats()
	if err != nil {
		return nil, fmt.Errorf("list worker heartbeats: %w", err)
	}
	passive, err := c.Source.PassiveHeartbeatRows()
	if err != nil {
		return nil, fmt.Errorf("list passive heartbeats: %w", err)
	}
	seen := make(map[string]struct{})
	rows := make([]json.RawMessage, 0)
	add := func(row json.RawMessage) {
		var envelope struct {
			Job struct {
				ID string `json:"id"`
			} `json:"job"`
		}
		if json.Unmarshal(row, &envelope) != nil || envelope.Job.ID == "" {
			return
		}
		if _, ok := seen[envelope.Job.ID]; ok {
			return
		}
		seen[envelope.Job.ID] = struct{}{}
		rows = append(rows, append(json.RawMessage(nil), row...))
	}
	for _, group := range workers {
		for _, row := range group {
			add(row)
		}
	}
	for _, row := range passive {
		add(row)
	}
	return rows, nil
}

// SchedulingCatalogMutations supplies ownership-aware operations for commands
// whose policy is independent of transport encoding. Supervisor implementations
// provide these callbacks using their live registry and durable artifact store.
type SchedulingCatalogMutations interface {
	ManagePassiveHeartbeat(activeSessionID, jobID, action string, edit *core.HeartbeatEdit) (json.RawMessage, bool, error)
	ManageWorkerHeartbeat(activeSessionID, jobID, action string, edit *core.HeartbeatEdit) (json.RawMessage, error)
	CancelWorkerCron(jobID string) (json.RawMessage, bool, error)
	CancelPassiveCron(jobID string) (json.RawMessage, bool, error)
	AddScheduledJob(command json.RawMessage) (json.RawMessage, string, bool, error)
	PromoteOwnedSession(sessionID, clientID string) error
}

// ManageHeartbeat tries the passive durable store first, then delegates to the
// resident worker when no passive row was mutated. Edit validation is supplied
// by the callback because schedule parsing belongs to core's cron module.
func ManageHeartbeat(ops SchedulingCatalogMutations, activeSessionID, jobID, action string, edit *core.HeartbeatEdit) (json.RawMessage, error) {
	if ops == nil {
		return nil, fmt.Errorf("scheduling mutations are required")
	}
	if action == "edit" && edit == nil {
		return nil, fmt.Errorf("Heartbeat edit payload is required")
	}
	row, managed, err := ops.ManagePassiveHeartbeat(activeSessionID, jobID, action, edit)
	if err != nil {
		return nil, err
	}
	if managed {
		return row, nil
	}
	return ops.ManageWorkerHeartbeat(activeSessionID, jobID, action, edit)
}

// CancelCron searches workers before passive storage, matching the selectorless
// cancel contract; callbacks report whether the given catalog owns the id.
func CancelCron(ops SchedulingCatalogMutations, jobID string) (json.RawMessage, error) {
	if ops == nil {
		return nil, fmt.Errorf("scheduling mutations are required")
	}
	row, found, err := ops.CancelWorkerCron(jobID)
	if err != nil {
		return nil, err
	}
	if found {
		return row, nil
	}
	row, found, err = ops.CancelPassiveCron(jobID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("No cron job found: %s", jobID)
	}
	return row, nil
}

// AddScheduledJob forwards a cron_add/heartbeat_set command and only promotes
// after successful forwarding when requested by the command.
func AddScheduledJob(ops SchedulingCatalogMutations, command json.RawMessage, clientID string, promote bool) (json.RawMessage, error) {
	if ops == nil {
		return nil, fmt.Errorf("scheduling mutations are required")
	}
	response, sessionID, succeeded, err := ops.AddScheduledJob(command)
	if err != nil {
		return nil, err
	}
	if !promote || !succeeded {
		return response, nil
	}
	if err := ops.PromoteOwnedSession(sessionID, clientID); err != nil {
		return nil, err
	}
	return response, nil
}

// SchedulingCommand is the wire fields consumed by the supervisor scheduling
// commands. Unknown command fields are ignored, as they are by Rust's rest map.
type SchedulingCommand struct {
	ID                  string          `json:"id"`
	Type                string          `json:"type"`
	ActiveSessionID     string          `json:"activeSessionId"`
	JobID               string          `json:"jobId"`
	Action              string          `json:"action"`
	IncludeInactive     bool            `json:"includeInactive"`
	PromoteOwnedSession bool            `json:"promoteOwnedSession"`
	Edit                json.RawMessage `json:"edit"`
}

// SchedulingResponse is the standalone response-line wire shape. omitempty
// matches the daemon protocol's absent data/error fields.
type SchedulingResponse struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

func schedulingSuccess(id, command string, data json.RawMessage) SchedulingResponse {
	return SchedulingResponse{ID: id, Type: "response", Command: command, Success: true, Data: data}
}
func schedulingFailure(id, command string, err error) SchedulingResponse {
	message := "unknown scheduling error"
	if err != nil {
		message = err.Error()
	}
	return SchedulingResponse{ID: id, Type: "response", Command: command, Success: false, Error: message}
}

// ParseHeartbeatEdit ports the TS/Rust payload validation and canonicalizes
// the delivery mode before handing the durable store an edit.
func ParseHeartbeatEdit(raw json.RawMessage) (core.HeartbeatEdit, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return core.HeartbeatEdit{}, fmt.Errorf("Heartbeat edit payload is required")
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return core.HeartbeatEdit{}, fmt.Errorf("Heartbeat edit payload is required")
	}
	var prompt, schedule, delivery string
	if json.Unmarshal(payload["prompt"], &prompt) != nil || json.Unmarshal(payload["schedule"], &schedule) != nil || json.Unmarshal(payload["deliveryMode"], &delivery) != nil {
		return core.HeartbeatEdit{}, fmt.Errorf("Heartbeat edit requires prompt, schedule, and deliveryMode")
	}
	var label *string
	if value, exists := payload["label"]; exists && string(value) != "null" {
		var s string
		if json.Unmarshal(value, &s) != nil {
			return core.HeartbeatEdit{}, fmt.Errorf("Heartbeat edit label must be a string or null")
		}
		label = &s
	}
	mode, err := core.NormalizeHeartbeatDeliveryMode(&delivery)
	if err != nil {
		return core.HeartbeatEdit{}, err
	}
	if mode == nil {
		return core.HeartbeatEdit{}, fmt.Errorf("invalid heartbeat delivery mode")
	}
	return core.HeartbeatEdit{Prompt: prompt, ScheduleText: schedule, Label: label, DeliveryMode: *mode}, nil
}

// SchedulingCatalogPolicy is an optional authorization seam. The supervisor
// supplies it for mutation commands; read-only catalog commands do not require it.
type SchedulingCatalogPolicy interface {
	AuthorizeSchedulingCommand(commandType, clientID string) error
}

// ExecuteSchedulingCommand maps catalog operations to the daemon's JSON
// response envelope. Catalog/storage/routing errors become failure responses;
// they never become successful empty catalogs.
func ExecuteSchedulingCommand(c SchedulingCatalog, ops SchedulingCatalogMutations, clientID string, raw json.RawMessage) SchedulingResponse {
	var command SchedulingCommand
	if err := json.Unmarshal(raw, &command); err != nil {
		return schedulingFailure("", "", err)
	}
	var data json.RawMessage
	var err error
	switch command.Type {
	case "heartbeat_manage", "cron_cancel", "cron_add", "heartbeat_set":
		if policy, ok := ops.(SchedulingCatalogPolicy); ok {
			if err = policy.AuthorizeSchedulingCommand(command.Type, clientID); err != nil {
				return schedulingFailure(command.ID, command.Type, err)
			}
		}
	}
	switch command.Type {
	case "cron_list":
		var jobs []core.AgentCronJob
		jobs, err = c.CronJobs(command.IncludeInactive)
		if err == nil {
			data, err = json.Marshal(struct {
				Jobs []core.AgentCronJob `json:"jobs"`
			}{jobs})
		}
	case "heartbeats_list":
		var rows []json.RawMessage
		rows, err = c.Heartbeats()
		if err == nil {
			data, err = json.Marshal(struct {
				Heartbeats []json.RawMessage `json:"heartbeats"`
			}{rows})
		}
	case "heartbeat_manage":
		var edit *core.HeartbeatEdit
		if command.Action == "edit" {
			var parsed core.HeartbeatEdit
			parsed, err = ParseHeartbeatEdit(command.Edit)
			if err == nil {
				edit = &parsed
			}
		} else if command.Action != "pause" && command.Action != "stop" {
			command.Action = "resume"
		}
		if err == nil {
			data, err = ManageHeartbeat(ops, command.ActiveSessionID, command.JobID, command.Action, edit)
		}
	case "cron_cancel":
		data, err = CancelCron(ops, command.JobID)
	case "cron_add", "heartbeat_set":
		data, err = AddScheduledJob(ops, raw, clientID, command.PromoteOwnedSession)
	default:
		err = fmt.Errorf("unsupported scheduling command: %s", strings.TrimSpace(command.Type))
	}
	if err != nil {
		return schedulingFailure(command.ID, command.Type, err)
	}
	return schedulingSuccess(command.ID, command.Type, data)
}

const PassiveCatalogRefreshInterval = 5 * time.Second

// PassiveScheduledJob is an artifact-backed job whose session file exists and
// is active, and which no live worker owns.
type PassiveScheduledJob struct {
	Job                  core.AgentCronJob
	Info                 SessionInfo
	CanonicalSessionFile string
}

type passiveCatalogSnapshot struct {
	rows      []PassiveScheduledJob
	scannedAt time.Time
}

// PassiveCatalog owns a stale-while-revalidate snapshot. IsOwned must consult
// the live registry after the filesystem scan, so a worker registered mid-scan
// cannot receive passive writes for its job.
type PassiveCatalog struct {
	AgentDir string
	IsOwned  func(path, canonicalPath string) bool
	mu       sync.Mutex
	snapshot *passiveCatalogSnapshot
	inflight chan struct{}
	epoch    uint64
}

func (p *PassiveCatalog) scan() []PassiveScheduledJob {
	out := make([]PassiveScheduledJob, 0)
	for _, job := range ScanScheduledJobs(p.AgentDir) {
		file := job.SessionFile
		if file == "" {
			continue
		}
		if _, err := os.Stat(file); err != nil {
			continue
		}
		info, ok := ReadSessionInfo(file)
		if !ok || info.State == nil || *info.State != "active" {
			continue
		}
		canonical := CanonicalSessionPath(file)
		if p.IsOwned != nil && p.IsOwned(file, canonical) {
			continue
		}
		out = append(out, PassiveScheduledJob{Job: job, Info: info, CanonicalSessionFile: canonical})
	}
	return out
}

func filterPassiveScheduledJobs(includeInactive bool, rows []PassiveScheduledJob) []PassiveScheduledJob {
	out := make([]PassiveScheduledJob, 0, len(rows))
	for _, row := range rows {
		if includeInactive || row.Job.Status == core.JobStatusActive || row.Job.Status == core.JobStatusPaused {
			out = append(out, row)
		}
	}
	return out
}

// Rows serves cached rows immediately when warm. Stale rows are returned while
// one asynchronous refresh runs; cold callers share one scan and wait for it.
func (p *PassiveCatalog) Rows(ctx context.Context, includeInactive bool) ([]PassiveScheduledJob, error) {
	p.mu.Lock()
	if p.snapshot != nil {
		rows := filterPassiveScheduledJobs(includeInactive, p.snapshot.rows)
		if time.Since(p.snapshot.scannedAt) >= PassiveCatalogRefreshInterval && p.inflight == nil {
			p.inflight = make(chan struct{})
			go p.refresh(p.inflight)
		}
		p.mu.Unlock()
		return rows, nil
	}
	if p.inflight == nil {
		p.inflight = make(chan struct{})
		go p.refresh(p.inflight)
	}
	wait := p.inflight
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-wait:
	}
	p.mu.Lock()
	if p.snapshot == nil {
		p.mu.Unlock()
		// An invalidation may have advanced the epoch while this cold caller
		// waited. Join the replacement scan rather than serving an empty view.
		return p.Rows(ctx, includeInactive)
	}
	rows := filterPassiveScheduledJobs(includeInactive, p.snapshot.rows)
	p.mu.Unlock()
	return rows, nil
}

func (p *PassiveCatalog) refresh(done chan struct{}) {
	p.mu.Lock()
	epoch := p.epoch
	p.mu.Unlock()
	rows := p.scan()
	p.mu.Lock()
	if p.epoch == epoch {
		p.snapshot = &passiveCatalogSnapshot{rows: rows, scannedAt: time.Now()}
	}
	if p.inflight == done {
		p.inflight = nil
	}
	close(done)
	p.mu.Unlock()
}

// Warmup starts the same shared refresh used by a cold catalog read.
func (p *PassiveCatalog) Warmup() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.snapshot == nil && p.inflight == nil {
		p.inflight = make(chan struct{})
		go p.refresh(p.inflight)
	}
}

// Invalidate prevents an in-flight scan from publishing pre-mutation rows.
func (p *PassiveCatalog) Invalidate() {
	p.mu.Lock()
	p.epoch++
	p.snapshot = nil
	p.mu.Unlock()
}

// WaitForAdoption mirrors the boot ordering gate: warmup starts only after the
// adoption pass signals or its channel closes.
func WaitForAdoption(ctx context.Context, adopted <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-adopted:
		return nil
	}
}

// DormantScheduledJobs returns due active jobs whose canonical session path is
// absent from the live set; these sessions are reported but never auto-resumed.
func DormantScheduledJobs(jobs []core.AgentCronJob, now uint64, liveFiles map[string]struct{}) []core.AgentCronJob {
	dormant := make([]core.AgentCronJob, 0)
	for _, job := range jobs {
		if job.Status != core.JobStatusActive || !core.IsDueJob(job, now) || strings.TrimSpace(job.SessionFile) == "" {
			continue
		}
		if _, ok := liveFiles[CanonicalSessionPath(job.SessionFile)]; !ok {
			dormant = append(dormant, job)
		}
	}
	return dormant
}
