package daemon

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
