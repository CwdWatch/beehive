package ai

import (
	"encoding/json"
	"sync"
	"time"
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
	Connections   map[string]*CachedCodexConnection
}
type CachedCodexConnection struct {
	Close        chan struct{}
	Busy         bool
	Generation   uint64
	ConnectionID uint64
}

var codexSessionState = CodexSessionState{Stats: map[string]WebSocketDebugStats{}, Fallback: map[string]bool{}, Continuations: map[string]map[uint64]json.RawMessage{}, Connections: map[string]*CachedCodexConnection{}}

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

func RegisterCodexConnection(sessionID string, connectionID uint64) *CachedCodexConnection {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	entry := &CachedCodexConnection{Close: make(chan struct{}, 1), ConnectionID: connectionID}
	codexSessionState.Connections[sessionID] = entry
	return entry
}
func SetCodexConnectionBusy(sessionID string, busy bool) {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	if entry := codexSessionState.Connections[sessionID]; entry != nil {
		entry.Busy = busy
	}
}
func CloseWebsocketSessions(sessionID *string) {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	closeEntry := func(key string) {
		if entry := codexSessionState.Connections[key]; entry != nil {
			select {
			case entry.Close <- struct{}{}:
			default:
			}
			delete(codexSessionState.Connections, key)
		}
	}
	if sessionID != nil {
		closeEntry(*sessionID)
		return
	}
	for key := range codexSessionState.Connections {
		closeEntry(key)
	}
}
func ScheduleSessionWebsocketExpiry(sessionID string) {
	codexSessionState.mu.Lock()
	entry := codexSessionState.Connections[sessionID]
	if entry == nil {
		codexSessionState.mu.Unlock()
		return
	}
	entry.Generation++
	generation := entry.Generation
	codexSessionState.mu.Unlock()
	go func() {
		time.Sleep(time.Duration(SessionWebsocketCacheTTLMS) * time.Millisecond)
		codexSessionState.mu.Lock()
		defer codexSessionState.mu.Unlock()
		entry := codexSessionState.Connections[sessionID]
		if entry == nil || entry.Generation != generation || entry.Busy {
			return
		}
		select {
		case entry.Close <- struct{}{}:
		default:
		}
		delete(codexSessionState.Connections, sessionID)
	}()
}

func ClearFailedFallback(sessionID string) {
	codexSessionState.mu.Lock()
	defer codexSessionState.mu.Unlock()
	delete(codexSessionState.Fallback, sessionID)
	if stats, ok := codexSessionState.Stats[sessionID]; ok {
		v := false
		stats.WebSocketFallbackActive = &v
		codexSessionState.Stats[sessionID] = stats
	}
}
