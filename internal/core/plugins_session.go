package core

import (
	"encoding/json"
	"log"
	"strings"
	"sync"
)

type ModelFacts struct {
	Provider      string `json:"provider"`
	ID            string `json:"id"`
	ContextWindow uint64 `json:"context_window"`
	MaxTokens     uint64 `json:"max_tokens"`
}
type SessionPlugins struct {
	Host     *PluginHost
	Session  RouteSession
	mu       sync.Mutex
	reported map[string]bool
	pending  []string
}

func NewSessionPlugins(host *PluginHost, session RouteSession) *SessionPlugins {
	return &SessionPlugins{Host: host, Session: session, reported: map[string]bool{}}
}
func (s *SessionPlugins) Run(hook string, model ModelFacts, facts map[string]any) []json.RawMessage {
	if facts == nil {
		facts = map[string]any{}
	}
	facts["session"] = s.Session
	facts["model"] = model
	a, e := s.Host.RunHook(hook, facts)
	errs := a.Errors
	if e != nil {
		errs = []string{e.Error()}
	}
	for _, failure := range errs {
		log.Printf("beehive: %s plugin hook: %s", hook, failure)
		plugin, _, found := strings.Cut(failure, ": ")
		if !found {
			plugin = "plugin host"
		}
		s.mu.Lock()
		if !s.reported[plugin] {
			s.reported[plugin] = true
			s.pending = append(s.pending, hook+" plugin hook: "+failure)
		}
		s.mu.Unlock()
	}
	if e != nil {
		return nil
	}
	return a.Results
}

// TakeFailureNotices returns first-failure notices awaiting session delivery.
func (s *SessionPlugins) TakeFailureNotices() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	notices := s.pending
	s.pending = nil
	return notices
}
