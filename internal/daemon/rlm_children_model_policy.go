package daemon

import "github.com/csmoke66/beehive/internal/core"

// SetAgentDir supplies the agent data directory used by child policy reads.
func (s *SupervisorChildSessions) SetAgentDir(agentDir string) {
	s.modelPolicyMu.Lock()
	s.agentDir = agentDir
	s.modelPolicyMu.Unlock()
}

// AgentDir returns the agent data directory used by child policy reads.
func (s *SupervisorChildSessions) AgentDir() string {
	s.modelPolicyMu.RLock()
	defer s.modelPolicyMu.RUnlock()
	return s.agentDir
}

// SetModelRefusalTelemetry supplies the worker's privacy-safe telemetry sink to child operations.
func (s *SupervisorChildSessions) SetModelRefusalTelemetry(sink core.TelemetryEventSink) {
	s.modelPolicyMu.Lock()
	s.modelRefusalTelemetry = sink
	s.modelPolicyMu.Unlock()
}

// ModelRefusalTelemetry returns the sink used by child model-policy enforcement.
func (s *SupervisorChildSessions) ModelRefusalTelemetry() core.TelemetryEventSink {
	s.modelPolicyMu.RLock()
	defer s.modelPolicyMu.RUnlock()
	return s.modelRefusalTelemetry
}
