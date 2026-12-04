// Package web serves Beehive’s browser interface and HTTP API.
package web

import (
	"embed"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed assets/*
var bundle embed.FS

const notBuilt = `<!doctype html><title>Beehive</title><body style="font-family:sans-serif;background:#050506;color:#f4f4f5;padding:2rem"><h1>Frontend not built</h1><p>Run <code>make web</code> and rebuild, or use <code>npm run dev</code> in <code>web/</code>.</p>`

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
	mux.HandleFunc("/", s.assets)
	return s.auth(mux)
}

func (s *appState) assets(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(filepath.Clean("/"+r.URL.Path), "/")
	if name == "." || name == "" {
		name = "index.html"
	}
	data, err := bundle.ReadFile("assets/" + name)
	if err != nil {
		data, err = bundle.ReadFile("assets/index.html")
	}
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, notBuilt)
		return
	}
	if typ := mimeType(name); typ != "" {
		w.Header().Set("Content-Type", typ)
	}
	_, _ = w.Write(data)
}

func mimeType(name string) string {
	switch filepath.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".woff2":
		return "font/woff2"
	}
	return ""
}

func (s *appState) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(r.Host)
		allowed := false
		for _, h := range s.options.AllowedHosts {
			if host == strings.ToLower(h) {
				allowed = true
				break
			}
		}
		if len(s.options.AllowedHosts) == 0 || !allowed {
			http.Error(w, "unexpected Host header", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			originHost := strings.TrimPrefix(strings.TrimPrefix(origin, "http://"), "https://")
			if originHost != r.Host {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		if s.options.Token != "" {
			if r.URL.Path == "/" && r.URL.Query().Get("token") == s.options.Token {
				http.SetCookie(w, &http.Cookie{Name: "bh_web_token", Value: s.options.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
			valid := false
			if c, err := r.Cookie("bh_web_token"); err == nil && constantTimeEqual(c.Value, s.options.Token) {
				valid = true
			}
			if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && constantTimeEqual(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), s.options.Token) {
				valid = true
			}
			if !valid {
				http.Error(w, "Unauthorized. Open the URL printed by `beehive web` (it carries the access token).", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Serve starts the web server on the supplied listener.
func Serve(listener net.Listener, options WebOptions, host WebHost) error {
	return http.Serve(listener, Router(options, host))
}
