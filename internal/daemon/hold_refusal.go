package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
		if r < 32 || r == 127 {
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
func refusalForFlavor(flavor HolderFlavor, hold HoldIdentity, path, exe string) string {
	id := ""
	if hold.ActiveSessionID != nil {
		id = *hold.ActiveSessionID
	}
	holder := "another process"
	if id != "" {
		holder = singleLine(id)
	} else if hold.PID != nil {
		holder = fmt.Sprintf("pid %d", *hold.PID)
	}
	lines := []string{}
	if flavor == ThisBuild {
		lines = append(lines, fmt.Sprintf("This session is currently open in another instance of Beehive (active in %s) — another daemon or window of Beehive holds the file's runtime lease.", holder), "", "• Continue where you left off:")
		if id != "" {
			lines = append(lines, "  beehive --daemon-socket <socket> --resume "+shellQuote(singleLine(id)), "  (<socket> is that instance's daemon socket, from the shell where you started it — that daemon owns this session)")
		} else {
			lines = append(lines, "  beehive --resume", "  (switch to the window or shell where that instance is running — its daemon owns this session)")
		}
	} else {
		lines = append(lines, fmt.Sprintf("This session is currently open in another process (active in %s) — a live process this daemon does not host holds the file's runtime lease.", holder), "")
	}
	lines = append(lines, "• Take over on this daemon:")
	if hold.PID != nil {
		kill := fmt.Sprintf("  kill %d", *hold.PID)
		if exe != "" && !strings.ContainsAny(exe, "\r\n") {
			kill += " # the holder is " + filepath.Base(exe)
		}
		lines = append(lines, kill, "  Then retry — the file unlocks when the holder exits.")
	} else {
		lines = append(lines, "  beehive shutdown --force", "  Then retry — it stops every daemon in the state root.")
	}
	label := "this session"
	if id != "" {
		label = singleLine(id)
	} else if path != "" {
		label = path
	}
	if n := refusalSessionName(path); n != "" {
		lines = append(lines, "", "Session: "+label+" ("+singleLine(n)+")")
	} else {
		lines = append(lines, "", "Session: "+label)
	}
	return strings.Join(lines, "\n")
}
func RefusalMessage(hold HoldIdentity, sessionPath string) string {
	exe, own := holderExecutable(hold.PID)
	return refusalForFlavor(classifyHolder(exe, own), hold, sessionPath, exe)
}
