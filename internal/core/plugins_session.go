package core

import (
	"encoding/json"
	"fmt"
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
	if len(errs) > 0 {
		s.mu.Lock()
		if !s.reported[hook] {
			s.reported[hook] = true
			fmt.Printf("%s plugin hook: %s\n", hook, strings.Join(errs, "; "))
		}
		s.mu.Unlock()
	}
	if e != nil {
		return nil
	}
	return a.Results
}
