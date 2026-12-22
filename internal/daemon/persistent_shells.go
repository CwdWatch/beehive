package daemon

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/db"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const persistentShellHome = "persistent-shells"
const persistentShellCommandCap = 512
const persistentShellTailBytes int64 = 64 * 1024

type persistentShell struct {
	ID        string `json:"id"`
	PID       uint32 `json:"pid"`
	StartID   string `json:"startId"`
	Command   string `json:"command"`
	StartedAt string `json:"startedAt"`
	SessionID string `json:"sessionId"`
}

func (shell *persistentShell) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return fmt.Errorf("invalid persistent shell record")
	}
	fields := map[string]any{
		"id": &shell.ID, "pid": &shell.PID, "startId": &shell.StartID,
		"command": &shell.Command, "startedAt": &shell.StartedAt, "sessionId": &shell.SessionID,
	}
	seen := make(map[string]bool, len(fields))
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("invalid persistent shell field")
		}
		var value json.RawMessage
		if err = decoder.Decode(&value); err != nil {
			return err
		}
		if target, known := fields[key]; known {
			if seen[key] || string(value) == "null" || !utf8.Valid(value) {
				return fmt.Errorf("invalid persistent shell field %q", key)
			}
			seen[key] = true
			if err = json.Unmarshal(value, target); err != nil {
				return err
			}
		}
	}
	if _, err = decoder.Token(); err != nil {
		return err
	}
	if len(seen) != len(fields) {
		return fmt.Errorf("missing persistent shell field")
	}
	return nil
}

func persistentShellFile(agentDir, id, kind string) string {
	return filepath.Join(agentDir, persistentShellHome, id+"."+kind)
}

func registeredPersistentShells(agentDir string) []persistentShell {
	d, err := db.OpenHome(agentDir)
	if err != nil {
		return nil
	}
	rows, err := d.Query(`SELECT id, pid, start_id, command, started_at, session_id FROM persistent_shells ORDER BY started_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var shells []persistentShell
	for rows.Next() {
		var shell persistentShell
		if rows.Scan(&shell.ID, &shell.PID, &shell.StartID, &shell.Command, &shell.StartedAt, &shell.SessionID) == nil {
			shells = append(shells, shell)
		}
	}
	return shells
}

func findPersistentShell(agentDir, id string) (persistentShell, bool) {
	for _, shell := range registeredPersistentShells(agentDir) {
		if shell.ID == id {
			return shell, true
		}
	}
	return persistentShell{}, false
}

func persistentShellRunsAsRegistered(shell persistentShell) bool {
	startID := leaseProcessStartID(int(shell.PID))
	return leaseProcessAlive(int(shell.PID)) && startID != nil && *startID == shell.StartID
}

func persistentShellGroupUnverified(shell persistentShell) bool {
	return !persistentShellRunsAsRegistered(shell) && processGroupExists(int(shell.PID))
}

func persistentShellActivityRow(shell persistentShell, status string) map[string]any {
	command := []rune(shell.Command)
	if len(command) > persistentShellCommandCap {
		command = command[:persistentShellCommandCap]
	}
	return map[string]any{"id": shell.ID, "command": string(command), "pid": shell.PID, "startedAt": shell.StartedAt, "status": status, "persistent": true}
}

func runningPersistentShells(agentDir, sessionID string) int {
	if sessionID == "" {
		return 0
	}
	count := 0
	for _, shell := range registeredPersistentShells(agentDir) {
		if shell.SessionID == sessionID && persistentShellRunsAsRegistered(shell) {
			count++
		}
	}
	return count
}

// LivePersistentShellRowsBySession lists verified live persistent shells for each assigned session.
func LivePersistentShellRowsBySession(agentDir string) map[string][]any {
	rows := make(map[string][]any)
	for _, shell := range registeredPersistentShells(agentDir) {
		if persistentShellRunsAsRegistered(shell) {
			rows[shell.SessionID] = append(rows[shell.SessionID], persistentShellActivityRow(shell, "running"))
		}
	}
	return rows
}

// PersistentShellRows lists registered shells, including finished and unverified records.
func PersistentShellRows(agentDir string) []any {
	shells := registeredPersistentShells(agentDir)
	rows := make([]any, 0, len(shells))
	for _, shell := range shells {
		running := persistentShellRunsAsRegistered(shell)
		status := "finished"
		if running {
			status = "running"
		} else if persistentShellGroupUnverified(shell) {
			status = "unverified"
		}
		row := persistentShellActivityRow(shell, status)
		row["sessionId"] = shell.SessionID
		var ended *uint64
		if status == "finished" {
			d, err := db.OpenHome(agentDir)
			if err == nil {
				rcPath := persistentShellFile(agentDir, shell.ID, "rc")
				if rc, err := os.ReadFile(rcPath); err == nil {
					if code, err := strconv.ParseInt(strings.TrimSpace(string(rc)), 10, 64); err == nil {
						if stat, err := os.Stat(rcPath); err == nil {
							if _, err := d.Exec(`UPDATE persistent_shells SET exit_code=?, ended_at=? WHERE id=?`, code, stat.ModTime().UnixMilli(), shell.ID); err == nil {
								_ = os.Remove(rcPath)
							}
						}
					}
				}
				var code, end sql.NullInt64
				if d.QueryRow(`SELECT exit_code, ended_at FROM persistent_shells WHERE id=?`, shell.ID).Scan(&code, &end) == nil {
					if code.Valid {
						row["exitCode"] = code.Int64
					} else {
						row["exitCode"] = nil
					}
					if end.Valid && end.Int64 >= 0 {
						ended = new(uint64(end.Int64))
					}
				}
			}
		} else {
			if now := time.Now().UnixMilli(); now >= 0 {
				ended = new(uint64(now))
			}
		}
		if start, ok := ISOToUnixMS(shell.StartedAt); ok && ended != nil {
			row["durationMs"] = *ended - min(*ended, start)
		} else {
			row["durationMs"] = nil
		}
		rows = append(rows, row)
	}
	return rows
}

// PersistentShellOutputTail returns the newest lines from the shell output, or nil for an unknown id.
func PersistentShellOutputTail(agentDir, id string, lines int) (*string, error) {
	shell, ok := findPersistentShell(agentDir, id)
	if !ok {
		return nil, nil
	}
	f, err := os.Open(persistentShellFile(agentDir, shell.ID, "out"))
	if err != nil {
		return nil, fmt.Errorf("could not read persistent shell output: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("could not read persistent shell output: %w", err)
	}
	if _, err = f.Seek(max(int64(0), info.Size()-persistentShellTailBytes), io.SeekStart); err != nil {
		return nil, fmt.Errorf("could not read persistent shell output: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, persistentShellTailBytes))
	if err != nil {
		return nil, fmt.Errorf("could not read persistent shell output: %w", err)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	all := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(data) == 0 {
		all = nil
	}
	if lines < 0 {
		lines = 0
	}
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	result := strings.Join(all, "\n")
	return &result, nil
}

// KillPersistentShell terminates only a process group whose recorded leader identity is verified.
func KillPersistentShell(agentDir, id string) (bool, error) {
	shell, ok := findPersistentShell(agentDir, id)
	if !ok {
		return false, nil
	}
	if !persistentShellRunsAsRegistered(shell) {
		if persistentShellGroupUnverified(shell) {
			return false, fmt.Errorf("cannot verify persistent shell group ownership; no signal sent")
		}
		return true, nil
	}
	if !signalProcessGroup(int(shell.PID), false) {
		return false, fmt.Errorf("could not signal persistent shell group")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processGroupExists(int(shell.PID)) {
			return true, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !persistentShellRunsAsRegistered(shell) && leaseProcessAlive(int(shell.PID)) {
		if persistentShellGroupUnverified(shell) {
			return false, fmt.Errorf("cannot verify persistent shell group ownership; no further signal sent")
		}
		return true, nil
	}
	if !signalProcessGroup(int(shell.PID), true) && processGroupExists(int(shell.PID)) {
		return false, fmt.Errorf("could not signal persistent shell group")
	}
	return true, nil
}

// RespondPersistentShell runs blocking filesystem/process work outside the request loop.
func RespondPersistentShell(commandID, typeName string, run func() (any, error)) <-chan []byte {
	result := make(chan []byte, 1)
	go func() {
		data, err := run()
		var response any
		if err != nil {
			response = RPCError(commandID, true, typeName, err.Error())
		} else if data == nil {
			response = RPCError(commandID, true, typeName, "Unknown persistent shell")
		} else {
			response = RPCSuccess(commandID, true, typeName, RPCResponseData{Present: true, Value: data})
		}
		line, marshalErr := json.Marshal(response)
		if marshalErr == nil {
			result <- append(line, '\n')
		}
		close(result)
	}()
	return result
}
