package web

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// WebOptions configures the web server and paths shared with the daemon/browser.
type WebOptions struct {
	Version       string
	SocketPath    string
	AgentDir      string
	Cwd           string
	Token         string
	AllowedHosts  []string
	InitialLaunch json.RawMessage
}

type appState struct {
	options    WebOptions
	scratch    string
	host       WebHost
	fileWrites sync.Mutex
	launchMu   sync.Mutex
	mu         sync.Mutex
	flows      map[string]*FlowShared
	nextFlowID atomic.Uint64
}

// Router builds the HTTP application: REST API, daemon WebSocket bridge, authentication gate,
// and embedded frontend fallback.
func Router(options WebOptions, host WebHost) http.Handler {
	scratch := filepath.Join(os.TempDir(), fmt.Sprintf("beehive-web-%d", os.Getpid()))
	s := &appState{options: options, scratch: scratch, host: host, flows: make(map[string]*FlowShared)}
	mux := http.NewServeMux()
	register := func(pattern string, methods []string, h http.Handler) { mux.Handle(pattern, allowMethods(methods, h)) }
	get := []string{http.MethodGet}
	post := []string{http.MethodPost}
	getPut := []string{http.MethodGet, http.MethodPut}
	register("/ws", get, http.HandlerFunc(s.bridge))
	register("/api/info", get, http.HandlerFunc(s.info))
	if len(options.InitialLaunch) != 0 {
		register("/api/initial-launch", post, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.launchMu.Lock()
			defer s.launchMu.Unlock()
			w.Header().Set("Cache-Control", "no-store")
			if len(s.options.InitialLaunch) == 0 {
				http.Error(w, "This in-memory session launch has already been used", http.StatusGone)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(s.options.InitialLaunch); err == nil {
				s.options.InitialLaunch = nil
			}
		}))
	}
	register("/api/settings", getPut, http.HandlerFunc(s.settings))
	register("/api/keybindings", get, http.HandlerFunc(s.keybindings))
	register("/api/groups", getPut, http.HandlerFunc(s.groups))
	register("/api/files", get, http.HandlerFunc(s.files))
	register("/api/upload", post, http.HandlerFunc(s.upload))
	register("/api/transcribe", []string{http.MethodGet, http.MethodPost}, http.HandlerFunc(s.transcribe))
	register("/api/download/", get, http.HandlerFunc(s.download))
	register("/api/changelog", get, http.HandlerFunc(s.changelog))
	register("/api/logs", get, http.HandlerFunc(s.logs))
	register("/api/logs/", get, http.HandlerFunc(s.logs))
	register("/api/auth/providers", get, http.HandlerFunc(s.hostAPI))
	register("/api/auth/flows", post, http.HandlerFunc(s.flowAPI))
	register("/api/auth/flows/", []string{http.MethodGet, http.MethodPost, http.MethodDelete}, http.HandlerFunc(s.flowAPI))
	register("/api/harness", []string{http.MethodGet, http.MethodPost, http.MethodDelete}, http.HandlerFunc(s.hostAPI))
	register("/api/share", post, http.HandlerFunc(s.hostAPI))
	register("/api/global-models", getPut, http.HandlerFunc(s.hostAPI))
	register("/api/child-policy", getPut, http.HandlerFunc(s.hostAPI))
	mux.Handle("/", http.HandlerFunc(s.serveAssets))
	return s.auth(mux)
}

func allowMethods(methods []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, m := range methods {
			if r.Method == http.MethodHead && m == http.MethodGet {
				getRequest := r.Clone(r.Context())
				getRequest.Method = http.MethodGet
				next.ServeHTTP(headResponseWriter{w}, getRequest)
				return
			}
			if r.Method == m {
				next.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Allow", strings.Join(methods, ", "))
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	})
}

type headResponseWriter struct{ http.ResponseWriter }

func (w headResponseWriter) Write(p []byte) (int, error) { return len(p), nil }

// Serve runs the web application on listener until it closes.
func Serve(listener net.Listener, options WebOptions, host WebHost) error {
	return http.Serve(listener, Router(options, host))
}
