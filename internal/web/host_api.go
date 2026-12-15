package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

func (s *appState) hostAPI(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/auth/providers":
		mode := AuthLogin
		seen := false
		for _, pair := range queryPairs(r.URL.RawQuery) {
			if pair[0] != "mode" {
				continue
			}
			if seen {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, "Failed to deserialize query string: duplicate field `mode`")
				return
			}
			seen = true
			mode = AuthMode(pair[1])
			if mode != AuthLogin && mode != AuthLogout {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, "Failed to deserialize query string: unknown variant `%s`, expected `login` or `logout`", pair[1])
				return
			}
		}
		rows := s.host.ProviderRows(r.Context(), mode)
		if rows == nil {
			rows = []ProviderRow{}
		}
		writeJSON(w, map[string]any{"providers": rows})
	case "/api/harness":
		if r.Method == http.MethodGet {
			session := ""
			seen := false
			for _, pair := range queryPairs(r.URL.RawQuery) {
				if pair[0] != "sessionFile" {
					continue
				}
				if seen {
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprint(w, "Failed to deserialize query string: duplicate field `sessionFile`")
					return
				}
				seen = true
				session = pair[1]
			}
			rows, e := s.host.HarnessEntries(session)
			if e != nil {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, e.Error())
				return
			}
			if rows == nil {
				rows = []json.RawMessage{}
			}
			writeJSON(w, map[string]any{"entries": rows})
			return
		}
		if r.Method == http.MethodPost {
			var q GlobalPromptEdit
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			entry, err := s.host.SaveGlobalPrompt(q)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, map[string]any{"entry": entry})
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
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, e.Error())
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
		v, e := s.host.GlobalModels()
		if e != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, e.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(v)
	case "/api/child-policy":
		if r.Method == http.MethodGet {
			session := ""
			seen := false
			for _, pair := range queryPairs(r.URL.RawQuery) {
				if pair[0] != "sessionFile" {
					continue
				}
				if seen {
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprint(w, "Failed to deserialize query string: duplicate field `sessionFile`")
					return
				}
				seen = true
				session = pair[1]
			}
			if !seen {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, "Failed to deserialize query string: missing field `sessionFile`")
				return
			}
			v, e := s.host.ChildPolicy(session)
			if e != nil {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, e.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(v)
			return
		}
		var q struct {
			SessionFile string          `json:"sessionFile"`
			Models      json.RawMessage `json:"models"`
			Effort      json.RawMessage `json:"effort"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		var m FieldUpdate[[]string]
		var e FieldUpdate[string]
		if q.Models != nil {
			if string(q.Models) == "null" {
				m = ClearField[[]string]()
			} else {
				var models []string
				if err := json.Unmarshal(q.Models, &models); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				m = SetField(models)
			}
		}
		if q.Effort != nil {
			if string(q.Effort) == "null" {
				e = ClearField[string]()
			} else {
				var effort string
				if err := json.Unmarshal(q.Effort, &effort); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				e = SetField(effort)
			}
		}
		if err := s.host.SetChildPolicy(q.SessionFile, m, e); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		v, err := s.host.ChildPolicy(q.SessionFile)
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(v)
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
