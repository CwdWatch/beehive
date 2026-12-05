package core

import (
	"context"
	"fmt"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// SessionEngine wiring setters keep optional runtime services owned by AgentSession.
func (s *AgentSession) SetImageModelRouter(router *ImageModelRouter) { s.ImageModelRouter = router }

// ApplyImageModelRouting selects a model for each admitted batch, and clears a
// prior route when the batch no longer requires it.
func (s *AgentSession) ApplyImageModelRouting(images []agent.ImageContent, batch []PromptBatchRow) error {
	router := s.ImageModelRouter
	if router == nil {
		return nil
	}
	state := s.Agent.State()
	if !state.IsStreaming {
		router.SwapTarget(nil)
		s.Agent.SetModelOverride(nil)
	}
	hasImages := len(images) > 0
	for _, row := range batch {
		if len(row.Images) > 0 {
			hasImages = true
			break
		}
	}
	decision, err := router.Decide(hasImages, string(state.ThinkingLevel))
	if err != nil {
		return err
	}
	var model types.Model
	thinkingLevel := state.ThinkingLevel
	switch value := decision.(type) {
	case nil:
		router.SwapTarget(nil)
		s.Agent.SetModelOverride(nil)
		return nil
	case types.Model:
		model = value
	case *types.Model:
		if value == nil {
			router.SwapTarget(nil)
			s.Agent.SetModelOverride(nil)
			return nil
		}
		model = *value
	case *ResolvedImageModel:
		if value == nil {
			router.SwapTarget(nil)
			s.Agent.SetModelOverride(nil)
			return nil
		}
		model = value.Model
		thinkingLevel = MapThinkingLevel(value.ThinkingLevel)
	default:
		router.SwapTarget(nil)
		s.Agent.SetModelOverride(nil)
		return fmt.Errorf("model conversion failed")
	}
	router.SwapTarget(decision)
	agentModel, err := modelForAgent(&model)
	if err != nil {
		router.SwapTarget(nil)
		s.Agent.SetModelOverride(nil)
		return fmt.Errorf("model conversion failed")
	}
	s.Agent.SetModelOverride(&agent.AgentModelOverride{Model: agentModel, ThinkingLevel: thinkingLevel})
	return nil
}
func (s *AgentSession) SetCompactionSummarySink(sink *SummaryDeltaSink) {
	s.CompactionSummarySink = sink
}
func (s *AgentSession) SetAuxiliaryModelContext(context *AuxiliaryModelContext) {
	s.AuxiliaryModel = context
}
func (s *AgentSession) SetSkills(skills []Skill)                        { s.Skills = skills }
func (s *AgentSession) SetSkillTelemetry(telemetry *SessionTelemetry)   { s.SkillTelemetry = telemetry }
func (s *AgentSession) SetKernelStateProbe(probe CompactionKernelProbe) { s.KernelState = probe }
func (s *AgentSession) SetAgentDir(dir string)                          { s.AgentDir = &dir }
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
