package ai

import "testing"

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
func TestWebsocketSSEFallbackLifecycle(t *testing.T) {
	session := "test-session-" + t.Name()
	ResetDebugStats(&session)
	t.Cleanup(func() { ResetDebugStats(&session) })
	if IsWebsocketSSEFallbackActive(&session) {
		t.Fatal("new session is pinned to SSE fallback")
	}
	RecordWebsocketSSEFallback(&session)
	if IsWebsocketSSEFallbackActive(&session) {
		t.Fatal("recording an SSE fallback should not pin the session")
	}
	stats := GetDebugStats(session)
	if stats == nil || stats.SSEFallbacks != 1 || stats.WebSocketFallbackActive == nil || *stats.WebSocketFallbackActive {
		t.Fatalf("fallback stats = %#v", stats)
	}
	ResetDebugStats(&session)
	if GetDebugStats(session) != nil || IsWebsocketSSEFallbackActive(&session) {
		t.Fatal("reset did not clear the session state")
	}
}

func TestWebsocketFailurePinsFallback(t *testing.T) {
	session := "failure-session-" + t.Name()
	ResetDebugStats(&session)
	t.Cleanup(func() { ResetDebugStats(&session) })
	RecordWebsocketFailure(&session, NewWebSocketRuntimeError("boom"))
	if !IsWebsocketSSEFallbackActive(&session) {
		t.Fatal("WebSocket failure did not pin SSE fallback")
	}
	stats := GetDebugStats(session)
	if stats == nil || stats.WebSocketFailures != 1 || stats.LastWebSocketError == nil || *stats.LastWebSocketError != "boom" || stats.WebSocketFallbackActive == nil || !*stats.WebSocketFallbackActive {
		t.Fatalf("failure stats = %#v", stats)
	}
	ClearFailedFallback(session)
	if IsWebsocketSSEFallbackActive(&session) {
		t.Fatal("failed SSE fallback remained pinned")
	}
	stats = GetDebugStats(session)
	if stats == nil || stats.WebSocketFallbackActive == nil || *stats.WebSocketFallbackActive {
		t.Fatalf("cleared fallback stats = %#v", stats)
	}
}
