package daemon

import "github.com/csmoke66/beehive/internal/core"

// adoptChildUsage transfers active child registrations when the session is rebuilt.
func (e *AgentSessionEngine) adoptChildUsage(built any) {
	if e.children == nil {
		return
	}
	session, ok := built.(*core.SessionEngine)
	if !ok || session.RlmUsage == nil {
		return
	}
	if previous, ok := e.children.UsageSink().(ProducerUsageSink); ok && previous.Producer != nil && previous.Producer != session.RlmUsage {
		session.RlmUsage.AdoptRegistrations(previous.Producer)
	}
	e.children.SetUsageSink(ProducerUsageSink{Producer: session.RlmUsage})
}
