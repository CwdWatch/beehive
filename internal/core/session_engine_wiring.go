package core

// SessionEngine wiring setters keep optional runtime services owned by AgentSession.
func (s *AgentSession) SetImageModelRouter(router any)       { s.ImageModelRouter = router }
func (s *AgentSession) SetCompactionSummarySink(sink any)    { s.CompactionSummarySink = sink }
func (s *AgentSession) SetAuxiliaryModelContext(context any) { s.AuxiliaryModel = context }
func (s *AgentSession) SetSkills(skills []interface{})       { s.Skills = skills }
func (s *AgentSession) SetAgentDir(dir string)               { s.AgentDir = dir }
func (s *AgentSession) SetAutoRefine(allowed bool, gates any) {
	s.AutoRefineAllowed = allowed
	s.RefinementSettings = gates
}
func (s *AgentSession) AutoRefineAllowedValue() bool     { return s.AutoRefineAllowed }
func (s *AgentSession) SetSemanticEdges(edges any)       { s.SemanticEdges = edges }
func (s *AgentSession) SetSideQuestionStream(stream any) { s.SideQuestionStreamFn = stream }
