package daemon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SessionInfo contains metadata used to list a persisted session.
type SessionInfo struct {
	Path              string
	ID                string
	Cwd               string
	Name              *string
	State             *string
	Model             *[2]string
	ThinkingLevel     *string
	ParentSessionPath *string
	RLMDepth          uint32
	Created           string
	Modified          string
	MessageCount      int
	FirstMessage      string
}

// ReadSessionInfo reads basic session metadata from a JSONL transcript.
func ReadSessionInfo(path string) (SessionInfo, bool) {
	h, ok := ReadSessionHeader(path)
	if !ok {
		return SessionInfo{}, false
	}
	result := SessionInfo{Path: path, ID: h.ID, Cwd: h.CWD, Created: h.Timestamp}
	if h.ParentSession != nil {
		result.ParentSessionPath = h.ParentSession
	}
	if h.RLMDepth != nil {
		result.RLMDepth = uint32(*h.RLMDepth)
	}
	f, err := os.Open(path)
	if err != nil {
		return SessionInfo{}, false
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scan.Scan() {
		var row struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Name      string `json:"name"`
			State     struct {
				Status string `json:"status"`
			} `json:"state"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scan.Bytes(), &row) != nil {
			continue
		}
		if row.Timestamp != "" {
			result.Modified = row.Timestamp
		}
		switch row.Type {
		case "session_info":
			if row.Name != "" {
				v := row.Name
				result.Name = &v
			}
		case "session_state":
			if row.State.Status != "" {
				v := row.State.Status
				result.State = &v
			}
		case "message":
			if row.Message.Role == "user" {
				result.MessageCount++
				if result.FirstMessage == "" {
					result.FirstMessage = rawMessageText(row.Message.Content)
				}
			}
		}
	}
	if scan.Err() != nil {
		return SessionInfo{}, false
	}
	if result.Modified == "" {
		result.Modified = result.Created
	}
	return result, true
}

func rawMessageText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// FindMostRecentSessionForCWD returns the newest listed session for cwd.
func FindMostRecentSessionForCWD(dir, cwd string) (SessionInfo, bool) {
	var best SessionInfo
	found := false
	var latest time.Time
	for _, s := range listSessions(dir) {
		if s.Cwd != cwd {
			continue
		}
		t, _ := time.Parse(time.RFC3339Nano, s.Modified)
		if !found || t.After(latest) {
			best = s
			latest = t
			found = true
		}
	}
	return best, found
}

func listSessions(dir string) []SessionInfo {
	files, _ := os.ReadDir(dir)
	var out []SessionInfo
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".jsonl" {
			continue
		}
		if info, ok := ReadSessionInfo(filepath.Join(dir, f.Name())); ok {
			out = append(out, info)
		}
	}
	return out
}
