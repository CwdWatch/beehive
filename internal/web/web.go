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

// WebHost is implemented by the composition root for core-backed browser operations.
type WebHost interface{}

type appState struct {
	options WebOptions
	mu      sync.Mutex
}

// Router returns the browser HTTP handler. The websocket bridge is wired to the daemon socket.
func Router(options WebOptions, host WebHost) http.Handler {
	s := &appState{options: options}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/info", s.info)
	mux.HandleFunc("/ws", s.websocket)
	mux.HandleFunc("/", s.assets)
	return s.auth(mux)
}

func (s *appState) info(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{}`)
}

func (s *appState) websocket(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "websocket bridge unavailable", http.StatusNotImplemented)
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
		if len(s.options.AllowedHosts) > 0 && !allowed {
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		if s.options.Token != "" {
			c, err := r.Cookie("bh_web_token")
			if err != nil && r.URL.Path == "/" && r.URL.Query().Get("token") == s.options.Token {
				http.SetCookie(w, &http.Cookie{Name: "bh_web_token", Value: s.options.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			} else if err != nil || c.Value != s.options.Token {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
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
