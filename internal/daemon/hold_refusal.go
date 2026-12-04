package daemon

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

type HoldIdentity struct {
	PID             *uint32
	ActiveSessionID *string
}
type HolderFlavor int

const (
	ThisBuild HolderFlavor = iota
	AnotherProcess
)

func singleLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
func classifyHolder(exe, own string) HolderFlavor {
	if exe == "" {
		return AnotherProcess
	}
	if own != "" && filepath.Clean(exe) == filepath.Clean(own) {
		return ThisBuild
	}
	name := strings.TrimSuffix(filepath.Base(exe), " (deleted)")
	if name == "beehive" {
		return ThisBuild
	}
	return AnotherProcess
}
func holderExecutable(pid *uint32) (string, string) {
	own, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(own); err == nil {
		own = resolved
	}
	if pid == nil {
		return "", own
	}
	exe := ""
	if runtime.GOOS == "linux" {
		exe, _ = os.Readlink(fmt.Sprintf("/proc/%d/exe", *pid))
	} else {
		out, err := exec.Command("ps", "-p", fmt.Sprint(*pid), "-o", "comm=").Output()
		if err == nil {
			exe = strings.TrimSpace(string(out))
		}
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, own
}
func refusalSessionName(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var found string
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 4*1024*1024)
	for scan.Scan() {
		line := scan.Bytes()
		if !strings.Contains(string(line), `"session_info"`) {
			continue
		}
		var v struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if json.Unmarshal(line, &v) == nil && v.Type == "session_info" && strings.TrimSpace(v.Name) != "" {
			found = strings.TrimSpace(v.Name)
		}
	}
	return found
}
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func holderID(hold HoldIdentity) string {
	if hold.ActiveSessionID != nil && *hold.ActiveSessionID != "" {
		return singleLine(*hold.ActiveSessionID)
	}
	if hold.PID != nil {
		return fmt.Sprintf("pid %d", *hold.PID)
	}
	return "another process"
}
func sessionLabel(hold HoldIdentity, path string) string {
	if hold.ActiveSessionID != nil && *hold.ActiveSessionID != "" {
		return singleLine(*hold.ActiveSessionID)
	}
	if path != "" {
		return path
	}
	return "this session"
}
func sessionFooter(hold HoldIdentity, path string) string {
	label := sessionLabel(hold, path)
	if name := refusalSessionName(path); name != "" {
		return fmt.Sprintf("Session: %s (%s)", label, singleLine(name))
	}
	return "Session: " + label
}
func takeOverLines(hold HoldIdentity, sweepBinary, holderExe string) []string {
	lines := []string{"• Take over on this daemon:"}
	if hold.PID != nil {
		kill := fmt.Sprintf("  kill %d", *hold.PID)
		if holderExe != "" && !strings.ContainsAny(holderExe, "\r\n") {
			kill += " # the holder is " + filepath.Base(holderExe)
		}
		lines = append(lines, kill, "  Then retry — the file unlocks when the holder exits.")
	} else {
		lines = append(lines, "  "+sweepBinary+" shutdown --force", "  Then retry — it stops every daemon in the state root.")
	}
	return lines
}
func refusalForFlavor(flavor HolderFlavor, hold HoldIdentity, path, exe string) string {
	holder := holderID(hold)
	id := ""
	if hold.ActiveSessionID != nil && *hold.ActiveSessionID != "" {
		id = *hold.ActiveSessionID
	}
	lines := []string{}
	if flavor == ThisBuild {
		lines = append(lines, fmt.Sprintf("This session is currently open in another instance of Beehive (active in %s) — another daemon or window of Beehive holds the file's runtime lease.", holder), "", "• Continue where you left off:")
		if id != "" {
			lines = append(lines, "  beehive --daemon-socket <socket> --resume "+shellQuote(singleLine(id)), "  (<socket> is that instance's daemon socket, from the shell where you started it — that daemon owns this session)")
		} else {
			lines = append(lines, "  beehive --resume", "  (switch to the window or shell where that instance is running — its daemon owns this session)")
		}
		lines = append(lines, "")
		lines = append(lines, takeOverLines(hold, "beehive", exe)...)
	} else {
		lines = append(lines, fmt.Sprintf("This session is currently open in another process (active in %s) — a live process this daemon does not host holds the file's runtime lease.", holder), "")
		lines = append(lines, takeOverLines(hold, "beehive", exe)...)
	}
	lines = append(lines, "", sessionFooter(hold, path))
	return strings.Join(lines, "\n")
}

// createFailureResponse preserves the typed session-already-active information
// used by clients to distinguish a lease conflict from other create errors.
func createFailureResponse(err error) DaemonResponse {
	message := err.Error()
	data := map[string]any{"command": "create"}
	var active *SessionAlreadyActiveError
	if errors.As(err, &active) {
		hold := HoldIdentity{PID: active.HolderPID, ActiveSessionID: active.ActiveSessionID}
		message = RefusalMessage(hold, active.SessionPath)
		data["errorInfo"] = map[string]any{"sessionAlreadyActive": map[string]any{"sessionPath": active.SessionPath, "activeSessionId": active.ActiveSessionID}}
	}
	return DaemonResponse{Type: "response", Success: false, Error: &message, Data: data}
}
func CreateFailureResponse(err error) DaemonResponse { return createFailureResponse(err) }

func RefusalMessage(hold HoldIdentity, sessionPath string) string {
	exe, own := holderExecutable(hold.PID)
	return refusalForFlavor(classifyHolder(exe, own), hold, sessionPath, exe)
}
