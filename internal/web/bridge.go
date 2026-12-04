package web

import (
	"net/http"
)

// The daemon bridge requires a WebSocket framing implementation; until the shared transport
// package is ported, reject upgrades rather than silently corrupting JSONL framing.
func (s *appState) bridge(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "websocket bridge unavailable", http.StatusNotImplemented)
}
