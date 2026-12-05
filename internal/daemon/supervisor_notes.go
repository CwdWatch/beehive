package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/telemetry"
)

const daemonEventSummaryWindow = time.Hour

type TelemetryClient = telemetry.TelemetryClient

type telemetryEventSink struct {
	client *TelemetryClient
}

func (sink telemetryEventSink) Track(name string, properties map[string]any) {
	sink.client.Track(name, telemetry.Properties(properties))
}

func (s *Supervisor) telemetryClient() *TelemetryClient {
	s.telemMu.Lock()
	defer s.telemMu.Unlock()
	return s.telem
}

func (s *Supervisor) takeTelemetryClient() *TelemetryClient {
	s.telemMu.Lock()
	defer s.telemMu.Unlock()
	client := s.telem
	s.telem = nil
	return client
}

func (s *Supervisor) telemetryEventSink() core.TelemetryEventSink {
	client := s.telemetryClient()
	if client == nil {
		return nil
	}
	return telemetryEventSink{client: client}
}

// DaemonEventCounts is the current telemetry summary window.
type DaemonEventCounts struct {
	windowStarted             time.Time
	counts                    map[string]uint64
	savedSessionsUsageRowsMax uint64
}

func NewDaemonEventCounts() DaemonEventCounts {
	return DaemonEventCounts{windowStarted: time.Now(), counts: make(map[string]uint64)}
}
func (c *DaemonEventCounts) ensure() {
	if c.counts == nil {
		c.counts = make(map[string]uint64)
		c.windowStarted = time.Now()
	}
}
func (c *DaemonEventCounts) Count(kind, exitReason string) {
	key := kind + "_count"
	if kind == "worker_exited" {
		if exitReason == "normal" {
			key = "worker_exited_normal_count"
		} else {
			key = "worker_exited_crash_count"
		}
	}
	c.ensure()
	c.counts[key]++
}
func (c *DaemonEventCounts) NoteSavedSessionsListed(rows uint64) {
	c.ensure()
	c.counts["saved_sessions_list_count"]++
	if rows > c.savedSessionsUsageRowsMax {
		c.savedSessionsUsageRowsMax = rows
	}
}
func (c *DaemonEventCounts) Snapshot() (map[string]uint64, uint64) {
	out := make(map[string]uint64, len(c.counts))
	for key, value := range c.counts {
		out[key] = value
	}
	return out, c.savedSessionsUsageRowsMax
}

// telemetryRecordingOn resolves the live environment/settings switch for every event so an
// opt-out applies immediately and cannot leak into a later summary window.
func (s *Supervisor) telemetryRecordingOn() bool {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	settings := core.CreateSettingsManager(cwd, s.options.AgentDir)
	return core.ResolveTelemetrySwitch(settings.TelemetryEnabledSetting()).Enabled()
}

func (s *Supervisor) initializeTelemetry() error {
	installID, err := telemetry.InstallID(s.options.AgentDir)
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	settings := core.CreateSettingsManager(cwd, s.options.AgentDir)
	localMirror := true
	if data, err := json.Marshal(settings.Settings()); err == nil {
		var persisted struct {
			Telemetry *struct {
				LocalMirror *bool `json:"localMirror"`
			} `json:"telemetry"`
		}
		if json.Unmarshal(data, &persisted) == nil && persisted.Telemetry != nil && persisted.Telemetry.LocalMirror != nil {
			localMirror = *persisted.Telemetry.LocalMirror
		}
	}
	config := telemetry.NewTelemetryClientConfig(installID)
	config.BaseProperties = telemetry.BaseProperties("daemon")
	config.Enabled = func() bool {
		settings := core.CreateSettingsManager(cwd, s.options.AgentDir)
		return core.ResolveTelemetrySwitch(settings.TelemetryEnabledSetting()).Enabled()
	}
	if localMirror {
		config.Sinks = []telemetry.TelemetrySink{telemetry.NewFileSink(s.options.AgentDir)}
	}
	client := telemetry.NewTelemetryClient(config)
	s.telemMu.Lock()
	s.telem = client
	s.telemMu.Unlock()
	return nil
}

// noteDaemonEvent aggregates frequent supervision events; opted-out events are discarded so
// they cannot leak into a later enabled window.
func (s *Supervisor) noteDaemonEvent(kind, exitReason string) {
	s.countDaemonEvent(func(counts *DaemonEventCounts) { counts.Count(kind, exitReason) })
}

func (s *Supervisor) noteSavedSessionsListed(rows uint64) {
	s.countDaemonEvent(func(counts *DaemonEventCounts) { counts.NoteSavedSessionsListed(rows) })
}

// countDaemonEvent applies one event to the current summary window and sends the completed
// hourly summary. Opted-out intervals are discarded rather than carried into later windows.
func (s *Supervisor) countDaemonEvent(update func(*DaemonEventCounts)) {
	if !s.telemetryRecordingOn() {
		return
	}
	client := s.telemetryClient()
	if client == nil {
		return
	}
	s.daemonEventCountsMu.Lock()
	defer s.daemonEventCountsMu.Unlock()
	update(&s.daemonEventCounts)
	if time.Since(s.daemonEventCounts.windowStarted) >= daemonEventSummaryWindow {
		sendDaemonEventSummary(client, s.daemonEventCounts)
		s.daemonEventCounts = NewDaemonEventCounts()
	}
}

func (s *Supervisor) noteChildrenClosed(count int) {
	if count == 0 || !s.telemetryRecordingOn() {
		return
	}
	if client := s.telemetryClient(); client != nil {
		core.TrackWorkerChildrenClosed(telemetryEventSink{client: client}, count)
	}
}
func (s *Supervisor) noteProviderStatusViewed(providers []core.ProviderStatus, policy core.ProviderStatusCachePolicy) {
	if !s.telemetryRecordingOn() {
		return
	}
	if client := s.telemetryClient(); client != nil {
		core.TrackProviderStatusViewed(telemetryEventSink{client: client}, providers, policy)
	}
}
func (s *Supervisor) noteDeletedChildUsageCaptured(source string, count int) {
	if !s.telemetryRecordingOn() {
		return
	}
	if client := s.telemetryClient(); client != nil {
		core.TrackDeletedChildUsageCaptured(telemetryEventSink{client: client}, source, count)
	}
}
func (s *Supervisor) noteCompactionAbortDeclared() {
	if !s.telemetryRecordingOn() {
		return
	}
	if client := s.telemetryClient(); client != nil {
		core.TrackCompactionAbortDeclared(telemetryEventSink{client: client})
	}
}
func (s *Supervisor) flushTelemetryOnExit(ctx context.Context) {
	client := s.takeTelemetryClient()
	if client == nil {
		return
	}
	s.daemonEventCountsMu.Lock()
	counts := s.daemonEventCounts
	s.daemonEventCounts = NewDaemonEventCounts()
	s.daemonEventCountsMu.Unlock()
	if len(counts.counts) != 0 {
		sendDaemonEventSummary(client, counts)
	}
	_ = client.Shutdown(ctx)
}

// ReportDormantScheduledJobs logs due jobs on saved sessions that were not adopted.
func (s *Supervisor) ReportDormantScheduledJobs(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	_, jobs := s.passiveCronStore()
	dormant := DormantScheduledJobs(jobs, NowMillis(), s.liveSessionFiles())
	for _, job := range dormant {
		s.logLine(fmt.Sprintf("scheduled job %s on %s is due but stays dormant: no session auto-boots on daemon start (resume the session to arm its schedule; the heartbeat catalog surfaces it)", job.ID, job.SessionFile))
	}
	if len(dormant) != 0 {
		s.logLine(fmt.Sprintf("%d due scheduled job(s) stayed dormant on not-running sessions (no auto-resume)", len(dormant)))
	}
}
func (s *Supervisor) publishSessionEvent(activeSessionID string, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		s.logLine("could not encode session event: " + err.Error())
		return
	}
	result := s.subscribers.Publish(activeSessionID, encoded)
	if len(result.Lagged) != 0 {
		s.logLine("clients " + strings.Join(result.Lagged, ", ") + " lagged on the session event queue: frames dropped (session " + activeSessionID + ")")
	}
}
func (s *Supervisor) logLine(message string) {
	s.log.Append("[" + NowISO() + "] " + CleanLogLine(message))
}
func (s *Supervisor) rlmSpawnLedgerFor(sessionDir *string) (*RlmSpawnLedger, error) {
	defaultDir, err := SessionsDir(s.options.AgentDir)
	if err != nil {
		return nil, err
	}
	requested := defaultDir
	if sessionDir != nil {
		requested, err = ExpandTilde(*sessionDir)
		if err != nil {
			return nil, err
		}
	}
	newLedger := func() *RlmSpawnLedger {
		return NewRLMChildLedger(s.options.AgentDir, requested)
	}
	if requested != defaultDir {
		return newLedger(), nil
	}
	s.rlmLedgerMu.Lock()
	defer s.rlmLedgerMu.Unlock()
	if s.rlmLedger != nil {
		return s.rlmLedger, nil
	}
	s.rlmLedger = newLedger()
	return s.rlmLedger, nil
}

// CleanLogLine prevents messages from forging adjacent log records.
func CleanLogLine(message string) string {
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(message)
}

// sendDaemonEventSummary emits only schema-approved counters, never session data.
func sendDaemonEventSummary(client *TelemetryClient, counts DaemonEventCounts) {
	core.TrackDaemonEventSummary(
		telemetryEventSink{client: client},
		uint64(time.Since(counts.windowStarted).Milliseconds()),
		counts.counts,
		counts.savedSessionsUsageRowsMax,
	)
}
