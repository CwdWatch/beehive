package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/db"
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

// ReadRLMSubagentDisplay returns the saved display record for a session directory.
func ReadRLMSubagentDisplay(home, dir string) *RLMSubagentDisplayEntry {
	d, err := db.OpenHome(home)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bh-daemon: open subagent display database: %v\n", err)
		return nil
	}
	var payload string
	if err := d.QueryRow(`SELECT payload FROM rlm_subagent_display WHERE session_dir=?`, CanonicalSessionPath(dir)).Scan(&payload); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			fmt.Fprintf(os.Stderr, "bh-daemon: read subagent display %s: %v\n", dir, err)
		}
		return nil
	}
	var entry RLMSubagentDisplayEntry
	if json.Unmarshal([]byte(payload), &entry) != nil || entry.Type != "rlm_subagent" || !validSubagentStatus(entry.Status) {
		return nil
	}
	return &entry
}

// WriteRLMSubagentDisplay updates the display record without resurrecting tombstones.
func WriteRLMSubagentDisplay(home string, entry RLMSubagentDisplayEntry) (bool, error) {
	d, err := db.OpenHome(home)
	if err != nil {
		return false, err
	}
	payload, err := json.Marshal(entry)
	if err != nil {
		return false, err
	}
	result, err := d.Exec(`INSERT INTO rlm_subagent_display(session_dir,status,payload) VALUES(?,?,?) ON CONFLICT(session_dir) DO UPDATE SET status=excluded.status,payload=excluded.payload WHERE rlm_subagent_display.status!='deleted' OR excluded.status='deleted'`, CanonicalSessionPath(entry.SessionDir), entry.Status, string(payload))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n != 0, err
}

const LegacyRegistryHeaderReadMaxBytes = 64 * 1024
