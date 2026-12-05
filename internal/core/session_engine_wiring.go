package core

import (
	"context"

	"github.com/csmoke66/beehive/internal/agent"
)

// SessionEngine wiring setters keep optional runtime services owned by AgentSession.
func (s *AgentSession) SetImageModelRouter(router *ImageModelRouter) { s.ImageModelRouter = router }
func (s *AgentSession) SetCompactionSummarySink(sink *SummaryDeltaSink) {
	s.CompactionSummarySink = sink
}
func (s *AgentSession) SetAuxiliaryModelContext(context *AuxiliaryModelContext) {
	s.AuxiliaryModel = context
}
func (s *AgentSession) SetSkills(skills []Skill) { s.Skills = skills }
func (s *AgentSession) SetAgentDir(dir string)   { s.AgentDir = &dir }
func (s *AgentSession) SetAutoRefine(allowed bool, gates AutoRefineGates) {
	s.AutoRefineAllowed = allowed
	s.AutoRefine = gates
}
func (s *AgentSession) AutoRefineAllowedValue() bool {
	return s.AutoRefineAllowed && s.HarnessRefinementsEnabled()
}
func (s *AgentSession) AutoRefineGates() AutoRefineGates { return s.AutoRefine }
func (s *AgentSession) SetSemanticEdges(edges *SemanticEdgeRecorder) {
	s.semanticEdgesMu.Lock()
	defer s.semanticEdgesMu.Unlock()
	s.SemanticEdges = edges
}
func (s *AgentSession) SemanticEdgeRecorder() *SemanticEdgeRecorder {
	s.semanticEdgesMu.Lock()
	defer s.semanticEdgesMu.Unlock()
	return s.SemanticEdges
}
func (s *AgentSession) SetSideQuestionStream(stream agent.StreamFn) {
	s.sideQuestionStreamMu.Lock()
	defer s.sideQuestionStreamMu.Unlock()
	s.SideQuestionStreamFn = &stream
}
func (s *AgentSession) SideQuestionStream() *agent.StreamFn {
	s.sideQuestionStreamMu.Lock()
	defer s.sideQuestionStreamMu.Unlock()
	return s.SideQuestionStreamFn
}
func (s *AgentSession) SetCompactionSettings(settings CompactionRuntimeSettings) {
	s.compactionMu.Lock()
	defer s.compactionMu.Unlock()
	s.Compaction = settings
}
func (s *AgentSession) CompactionSettings() CompactionRuntimeSettings {
	s.compactionMu.RLock()
	defer s.compactionMu.RUnlock()
	return s.Compaction
}
func (s *AgentSession) AutoCompactionEnabled() bool { return s.CompactionSettings().Enabled }
func (s *AgentSession) SetAutoCompactionEnabled(enabled bool) {
	s.compactionMu.Lock()
	defer s.compactionMu.Unlock()
	s.Compaction.Enabled = enabled
}
func (s *AgentSession) SetPlugins(plugins *SessionPlugins)     { s.Plugins = plugins }
func (s *AgentSession) PluginsValue() *SessionPlugins          { return s.Plugins }
func (s *AgentSession) SetUsageStore(store RlmChildUsageStore) { s.UsageStore = store }
func (s *AgentSession) RecordModelUsage(usage *ModelUsage) {
	if usage == nil || s.UsageStore == nil {
		return
	}
	go func() {
		if err := s.UsageStore.AppendModelUsage(context.Background(), s.Session.GetSessionID(), *usage); err != nil {
			println("bh-core: model usage row not persisted:", err.Error())
		}
	}()
}
