package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (s *appState) info(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	writeJSON(w, map[string]any{"version": "0.1.0", "cwd": s.options.Cwd, "agentDir": s.options.AgentDir, "socketPath": s.options.SocketPath, "exportDir": filepath.Join(os.TempDir(), fmt.Sprintf("beehive-web-%d", os.Getpid()), "exports"), "uploadDir": filepath.Join(os.TempDir(), fmt.Sprintf("beehive-web-%d", os.Getpid()), "uploads")})
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func readObject(path string) (map[string]json.RawMessage, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return map[string]json.RawMessage{}, nil
	}
	if e != nil {
		return nil, e
	}
	if strings.TrimSpace(string(b)) == "" {
		return map[string]json.RawMessage{}, nil
	}
	var m map[string]json.RawMessage
	e = json.Unmarshal(b, &m)
	if e == nil && m == nil {
		e = fmt.Errorf("%s is not a JSON object", path)
	}
	return m, e
}
func (s *appState) settings(w http.ResponseWriter, r *http.Request) {
	p := filepath.Join(s.options.AgentDir, "settings.json")
	if r.Method == http.MethodGet {
		m, e := readObject(p)
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		writeJSON(w, m)
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", 405)
		return
	}
	var patch map[string]json.RawMessage
	if json.NewDecoder(r.Body).Decode(&patch) != nil {
		http.Error(w, "invalid JSON", 400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, e := readObject(p)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	for k, v := range patch {
		if string(v) == "null" {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	if e = os.MkdirAll(s.options.AgentDir, 0700); e == nil {
		var b []byte
		b, e = json.MarshalIndent(m, "", "  ")
		if e == nil {
			tmp := p + ".web-tmp"
			e = os.WriteFile(tmp, b, 0600)
			if e == nil {
				e = os.Rename(tmp, p)
			}
		}
	}
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, m)
}
func (s *appState) keybindings(w http.ResponseWriter, r *http.Request) {
	m, e := readObject(filepath.Join(s.options.AgentDir, "keybindings.json"))
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, m)
}
func (s *appState) groups(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(s.options.AgentDir, "agents-view-groups")
	if r.Method == http.MethodGet {
		entries, e := os.ReadDir(dir)
		if os.IsNotExist(e) {
			writeJSON(w, map[string]string{})
			return
		}
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		m := map[string]string{}
		for _, x := range entries {
			id := x.Name()
			if !validID(id) {
				continue
			}
			b, e := os.ReadFile(filepath.Join(dir, id))
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
			if len(b) > 0 {
				m[id] = string(b)
			}
		}
		writeJSON(w, m)
		return
	}
	var q struct {
		SessionID string `json:"sessionId"`
		Label     string `json:"label"`
	}
	if r.Method != http.MethodPut || json.NewDecoder(r.Body).Decode(&q) != nil || !validID(q.SessionID) {
		http.Error(w, "invalid session id", 400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	target := filepath.Join(dir, q.SessionID)
	if strings.TrimSpace(q.Label) == "" {
		if e := os.Remove(target); e != nil && !os.IsNotExist(e) {
			http.Error(w, e.Error(), 500)
			return
		}
	} else {
		if e := os.MkdirAll(dir, 0700); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		tmp := filepath.Join(dir, fmt.Sprintf(".web-%d", os.Getpid()))
		e := os.WriteFile(tmp, []byte(strings.TrimSpace(q.Label)), 0600)
		if e == nil {
			e = os.Rename(tmp, target)
		}
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
	}
	r.Method = http.MethodGet
	s.groups(w, r)
}
func validID(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
