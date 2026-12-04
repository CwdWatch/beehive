package ai

import (
	"encoding/json"
	"sync"
)

type WebSocketDebugStats struct {
	Requests, ConnectionsCreated, ConnectionsReused, CachedContextRequests, StoreTrueRequests uint64
	FullContextRequests, DeltaRequests, LastInputItems                                        uint64
	LastDeltaInputItems                                                                       *uint64
	LastPreviousResponseID                                                                    *string
	WebSocketFailures, SSEFallbacks                                                           uint64
	WebSocketFallbackActive                                                                   *bool
	LastWebSocketError                                                                        *string
}
type CodexSessionState struct {
	mu            sync.Mutex
	Stats         map[string]WebSocketDebugStats
	Fallback      map[string]bool
	Continuations map[string]map[uint64]json.RawMessage
}

var codexSessionState = CodexSessionState{Stats: map[string]WebSocketDebugStats{}, Fallback: map[string]bool{}, Continuations: map[string]map[uint64]json.RawMessage{}}

func IsWebsocketSSEFallbackActive(sessionID *string) bool {
	if sessionID == nil {
		return false
	}
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	return codexSessionState.Fallback[*sessionID]
}
func RecordWebsocketSSEFallback(sessionID *string) {
	if sessionID == nil {
		return
	}
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	s := codexSessionState.Stats[*sessionID]
	s.SSEFallbacks++
	v := codexSessionState.Fallback[*sessionID]
	s.WebSocketFallbackActive = &v
	codexSessionState.Stats[*sessionID] = s
}
func RecordWebsocketFailure(sessionID *string, err error) {
	if sessionID == nil {
		return
	}
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	codexSessionState.Fallback[*sessionID] = true
	s := codexSessionState.Stats[*sessionID]
	s.WebSocketFailures++
	e := err.Error()
	s.LastWebSocketError = &e
	v := true
	s.WebSocketFallbackActive = &v
	codexSessionState.Stats[*sessionID] = s
}
func GetDebugStats(sessionID string) *WebSocketDebugStats {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	v, ok := codexSessionState.Stats[sessionID]
	if !ok {
		return nil
	}
	return &v
}
func ResetDebugStats(sessionID *string) {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	if sessionID == nil {
		codexSessionState.Stats = map[string]WebSocketDebugStats{}
		codexSessionState.Fallback = map[string]bool{}
		return
	}
	delete(codexSessionState.Stats, *sessionID)
	delete(codexSessionState.Fallback, *sessionID)
}
func RecordRequestStats(sessionID string, reused, useCachedContext bool, requestBody map[string]any) {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	s := codexSessionState.Stats[sessionID]
	s.Requests++
	if reused {
		s.ConnectionsReused++
	} else {
		s.ConnectionsCreated++
	}
	if useCachedContext {
		s.CachedContextRequests++
	}
	if requestBody["store"] == true {
		s.StoreTrueRequests++
	}
	var input uint64
	if items, ok := requestBody["input"].([]any); ok {
		input = uint64(len(items))
	}
	s.LastInputItems = input
	if id, ok := requestBody["previous_response_id"].(string); ok {
		s.DeltaRequests++
		s.LastDeltaInputItems = &input
		s.LastPreviousResponseID = &id
	} else {
		s.FullContextRequests++
		s.LastDeltaInputItems = nil
		s.LastPreviousResponseID = nil
	}
	codexSessionState.Stats[sessionID] = s
}
func ClearContinuation(sessionID string, connectionID uint64) {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	delete(codexSessionState.Continuations[sessionID], connectionID)
}
func TakeContinuationFor(sessionID string, connectionID uint64) json.RawMessage {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	value := codexSessionState.Continuations[sessionID][connectionID]
	delete(codexSessionState.Continuations[sessionID], connectionID)
	return value
}
func SetContinuation(sessionID string, connectionID uint64, value json.RawMessage) {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	if codexSessionState.Continuations[sessionID] == nil {
		codexSessionState.Continuations[sessionID] = map[uint64]json.RawMessage{}
	}
	codexSessionState.Continuations[sessionID][connectionID] = append(json.RawMessage(nil), value...)
}
