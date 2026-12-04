// Package web serves Beehive’s browser interface and HTTP API.
package web

import (
	"net"
	"net/http"
	"sync"
)

// WebOptions configures the browser server.
type WebOptions struct {
	SocketPath   string
	AgentDir     string
	Cwd          string
	Token        string
	AllowedHosts []string
}

type appState struct {
	options WebOptions
	host    WebHost
	mu      sync.Mutex
	flows   map[string]*FlowShared
}

// Router returns the browser HTTP handler. The websocket bridge is wired to the daemon socket.
func Router(options WebOptions, host WebHost) http.Handler {
	s := &appState{options: options, host: host, flows: make(map[string]*FlowShared)}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/info", s.info)
	mux.HandleFunc("/api/settings", s.settings)
	mux.HandleFunc("/api/keybindings", s.keybindings)
	mux.HandleFunc("/api/groups", s.groups)
	mux.HandleFunc("/api/files", s.files)
	mux.HandleFunc("/api/upload", s.upload)
	mux.HandleFunc("/api/download/", s.download)
	mux.HandleFunc("/api/changelog", s.changelog)
	mux.HandleFunc("/api/logs", s.logs)
	mux.HandleFunc("/api/logs/", s.logs)
	mux.HandleFunc("/api/auth/providers", s.hostAPI)
	mux.HandleFunc("/api/auth/flows", s.flowAPI)
	mux.HandleFunc("/api/auth/flows/", s.flowAPI)
	mux.HandleFunc("/api/harness", s.hostAPI)
	mux.HandleFunc("/api/share", s.hostAPI)
	mux.HandleFunc("/api/global-models", s.hostAPI)
	mux.HandleFunc("/api/child-policy", s.hostAPI)
	mux.HandleFunc("/ws", s.bridge)
	mux.HandleFunc("/", s.serveAssets)
	return s.auth(mux)
}

// Serve starts the web server on the supplied listener.
func Serve(listener net.Listener, options WebOptions, host WebHost) error {
	return http.Serve(listener, Router(options, host))
}
