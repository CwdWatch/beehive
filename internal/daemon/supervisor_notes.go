package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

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
