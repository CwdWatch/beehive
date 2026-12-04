package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

func (s *appState) hostAPI(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/auth/providers":
		rows, e := s.host.ProviderRows(r.Context(), AuthMode(r.URL.Query().Get("mode")))
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		if r.URL.Query().Get("mode") == "" {
			rows, e = s.host.ProviderRows(r.Context(), AuthLogin)
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
		}
		writeJSON(w, map[string]any{"providers": rows})
	case "/api/harness":
		if r.Method == http.MethodGet {
			rows, e := s.host.HarnessEntries(r.URL.Query().Get("sessionFile"))
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
			writeJSON(w, map[string]any{"entries": rows})
			return
		}
		if r.Method == http.MethodDelete {
			var q struct {
				SessionFile string          `json:"sessionFile"`
				Entry       json.RawMessage `json:"entry"`
			}
			if json.NewDecoder(r.Body).Decode(&q) != nil {
				http.Error(w, "invalid request", 400)
				return
			}
			if e := s.host.DeleteHarnessEntry(q.SessionFile, q.Entry); e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			w.WriteHeader(204)
			return
		}
	case "/api/global-models":
		if r.Method == http.MethodGet {
			v, e := s.host.GlobalModels()
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(v)
			return
		}
		var q struct {
			Models []string `json:"models"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		if e := s.host.SetGlobalModels(q.Models); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		w.WriteHeader(204)
	case "/api/child-policy":
		session := r.URL.Query().Get("sessionFile")
		if session == "" {
			var q struct {
				SessionFile string `json:"sessionFile"`
			}
			if json.NewDecoder(r.Body).Decode(&q) == nil {
				session = q.SessionFile
			}
		}
		if r.Method == http.MethodGet {
			v, e := s.host.ChildPolicy(session)
			if e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(v)
			return
		}
		var q struct {
			SessionFile string      `json:"sessionFile"`
			Models      *([]string) `json:"models"`
			Effort      *string     `json:"effort"`
			ClearModels bool        `json:"clearModels"`
			ClearEffort bool        `json:"clearEffort"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		var m FieldUpdate[[]string]
		var e FieldUpdate[string]
		if q.Models != nil {
			m = FieldUpdate[[]string]{Set: true, Value: *q.Models}
		}
		if q.ClearModels {
			m = FieldUpdate[[]string]{Clear: true}
		}
		if q.Effort != nil {
			e = FieldUpdate[string]{Set: true, Value: *q.Effort}
		}
		if q.ClearEffort {
			e = FieldUpdate[string]{Clear: true}
		}
		if err := s.host.SetChildPolicy(q.SessionFile, m, e); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.WriteHeader(204)
	case "/api/share":
		var q struct {
			Path string `json:"path"`
			Name string `json:"name"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		name := q.Name
		if name == "" {
			name = filepath.Base(q.Path)
		}
		f, e := os.Open(q.Path)
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		defer f.Close()
		links, e := s.host.ShareGist(context.Background(), f)
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		writeJSON(w, links)
	default:
		http.NotFound(w, r)
	}
}
