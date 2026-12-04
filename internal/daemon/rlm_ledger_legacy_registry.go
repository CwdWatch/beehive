package daemon

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type LegacyRLMSubagentEntry struct {
	ChildID           string          `json:"childId"`
	SessionName       string          `json:"sessionName"`
	SessionFile       string          `json:"sessionFile"`
	RLMDepth          uint32          `json:"rlmDepth"`
	Status            string          `json:"status"`
	SessionDir        string          `json:"sessionDir"`
	ParentSessionID   string          `json:"parentSessionId"`
	ParentSessionFile string          `json:"parentSessionFile"`
	RLMParentNodeID   *string         `json:"rlmParentNodeId,omitempty"`
	Prompt            *string         `json:"prompt,omitempty"`
	SpawnCode         *string         `json:"spawnCode,omitempty"`
	Model             json.RawMessage `json:"model,omitempty"`
	CreatedAt         uint64          `json:"createdAt"`
}
type RLMSubagentDisplayEntry struct {
	Type            string          `json:"type"`
	ChildID         string          `json:"childId"`
	SessionName     string          `json:"sessionName"`
	SessionDir      string          `json:"sessionDir"`
	SessionFile     string          `json:"sessionFile"`
	RLMParentNodeID *string         `json:"rlmParentNodeId,omitempty"`
	Prompt          *string         `json:"prompt,omitempty"`
	SpawnCode       *string         `json:"spawnCode,omitempty"`
	Model           json.RawMessage `json:"model,omitempty"`
	Status          string          `json:"status"`
	CreatedAt       uint64          `json:"createdAt"`
}

func validSubagentStatus(s string) bool { return s == "running" || s == "completed" || s == "deleted" }

// ReadRLMSubagentDisplay tolerates missing, invalid, stale, or unsupported entries.
func ReadRLMSubagentDisplay(dir string) *RLMSubagentDisplayEntry {
	data, err := os.ReadFile(filepath.Join(dir, "rlm-subagent.json"))
	if err != nil {
		return nil
	}
	var entry RLMSubagentDisplayEntry
	if json.Unmarshal(data, &entry) != nil || entry.Type != "rlm_subagent" || !validSubagentStatus(entry.Status) {
		return nil
	}
	return &entry
}

// WriteRLMSubagentDisplay atomically writes a private display record without resurrecting tombstones.
func WriteRLMSubagentDisplay(entry RLMSubagentDisplayEntry) (bool, error) {
	if entry.Status != "deleted" {
		if old := ReadRLMSubagentDisplay(entry.SessionDir); old != nil && old.Status == "deleted" {
			return false, nil
		}
	}
	if err := os.MkdirAll(entry.SessionDir, 0700); err != nil {
		return false, err
	}
	payload, err := json.Marshal(entry)
	if err != nil {
		return false, err
	}
	file, err := os.CreateTemp(entry.SessionDir, "rlm-subagent.json.*.tmp")
	if err != nil {
		return false, err
	}
	name := file.Name()
	defer os.Remove(name)
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(append(payload, '\n'))
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	if err = os.Rename(name, filepath.Join(entry.SessionDir, "rlm-subagent.json")); err != nil {
		return false, err
	}
	return true, nil
}

const LegacyRegistryHeaderReadMaxBytes = 64 * 1024

// LegacyRegistryPath computes the per-parent registry from its bounded session header.
func LegacyRegistryPath(sessionFile string) (string, bool) {
	f, err := os.Open(sessionFile)
	if err != nil {
		return "", false
	}
	defer f.Close()
	line, err := bufio.NewReader(io.LimitReader(f, LegacyRegistryHeaderReadMaxBytes+1)).ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", false
	}
	if len(line) > LegacyRegistryHeaderReadMaxBytes {
		return "", false
	}
	var header struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &header) != nil || header.ID == "" {
		return "", false
	}
	return filepath.Join(filepath.Dir(filepath.Dir(sessionFile)), "session-artifacts", header.ID, "rlm-subagents.jsonl"), true
}

// ReadLegacyRLMSubagentRegistry tolerates malformed lines and returns the latest valid row per child.
func ReadLegacyRLMSubagentRegistry(sessionFile string) []LegacyRLMSubagentEntry {
	path, ok := LegacyRegistryPath(sessionFile)
	if !ok {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	latest := map[string]LegacyRLMSubagentEntry{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry LegacyRLMSubagentEntry
		if json.Unmarshal([]byte(line), &entry) != nil || entry.ChildID == "" || entry.SessionFile == "" || !validSubagentStatus(entry.Status) {
			continue
		}
		latest[entry.ChildID] = entry
	}
	result := make([]LegacyRLMSubagentEntry, 0, len(latest))
	for _, entry := range latest {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ChildID < result[j].ChildID })
	return result
}
