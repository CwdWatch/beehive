package daemon

import (
	"context"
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
	switchValue := TelemetryEnabledSwitch(cwd, s.options.AgentDir)
	return switchValue.Enabled()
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
	update(s.daemonEventCounts)
	if time.Since(s.daemonEventCounts.windowStarted) >= daemonEventSummaryWindow {
		sendDaemonEventSummary(client, *s.daemonEventCounts)
		*s.daemonEventCounts = NewDaemonEventCounts()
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
func (s *Supervisor) noteProviderStatusViewed(providers []core.ProviderStatus, refresh bool) {
	if !s.telemetryRecordingOn() {
		return
	}
	client := s.telemetryClient()
	if client == nil {
		return
	}
	failed := 0
	for _, provider := range providers {
		if provider.State == core.StateExpired || provider.State == core.StateError {
			failed++
		}
	}
	client.Track("provider status viewed", telemetry.Properties{
		"provider_count": len(providers),
		"error_count":    failed,
		"refresh":        refresh,
	})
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
func (s *Supervisor) publishSessionEvent(activeSessionID string, payload any) {
	result := s.sessionSubscribers.Publish(activeSessionID, payload)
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
		log := NewRotatingLog(DaemonLogPath(s.options.SocketPath, s.options.AgentDir))
		return NewRLMChildLedger(s.options.AgentDir, requested, func(message string) { log.Append("[" + NowISO() + "] " + message) })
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
	properties := telemetry.Properties{
		"kind":      "summary",
		"window_ms": uint64(time.Since(counts.windowStarted).Milliseconds()),
	}
	for key, count := range counts.counts {
		properties[key] = count
	}
	if _, ok := counts.counts["saved_sessions_list_count"]; ok {
		properties["saved_sessions_usage_rows_max"] = counts.savedSessionsUsageRowsMax
	}
	client.Track("daemon event", properties)
}
