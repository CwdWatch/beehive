package web

import (
	"embed"
	"net/http"
	"path"
	"path/filepath"
	"strings"
)

//go:embed assets/*
var bundle embed.FS

const notBuilt = `<!doctype html><title>Beehive</title><body style="font-family:sans-serif;background:#050506;color:#f4f4f5;padding:2rem"><h1>Frontend not built</h1><p>Run <code>make web</code> and rebuild, or use <code>npm run dev</code> in <code>web/</code>.</p>`

func assetContentType(name string) string {
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	switch ext {
	case "html":
		return "text/html; charset=utf-8"
	case "js", "mjs":
		return "text/javascript; charset=utf-8"
	case "css":
		return "text/css; charset=utf-8"
	case "json", "map":
		return "application/json"
	case "svg":
		return "image/svg+xml"
	case "png":
		return "image/png"
	case "ico":
		return "image/x-icon"
	case "woff2":
		return "font/woff2"
	case "woff":
		return "font/woff"
	default:
		return "application/octet-stream"
	}
}

// serveAssets returns embedded files and applies the SPA index fallback. API paths never fall
// through to the frontend, while fingerprinted asset paths can be cached forever.
func (s *appState) serveAssets(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if strings.HasPrefix(name, "api/") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if name != "" {
		if body, err := bundle.ReadFile("assets/" + name); err == nil {
			cache := "no-cache"
			if strings.HasPrefix(name, "assets/") {
				cache = "public, max-age=31536000, immutable"
			}
			w.Header().Set("Content-Type", assetContentType(name))
			w.Header().Set("Cache-Control", cache)
			_, _ = w.Write(body)
			return
		}
	}
	if index, err := bundle.ReadFile("assets/index.html"); err == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(notBuilt))
}
