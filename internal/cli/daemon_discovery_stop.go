package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

type StopOutcome struct {
	Reaped bool
	Text   string
}

func reaped(text string) StopOutcome  { return StopOutcome{true, text} }
func skipped(text string) StopOutcome { return StopOutcome{false, text} }

// RunPs prints the discovered services as JSON or a table.
func RunPs(jsonOutput bool, root DaemonStateRoot) {
	daemons := discoverDaemons(root)
	if jsonOutput {
		printJSON(daemons)
		return
	}
	if len(daemons) == 0 {
		fmt.Println("No background services found.")
		return
	}
	fmt.Println(FormatDaemonListTable(daemons))
}
func RunReap(jsonOutput bool, root DaemonStateRoot) int {
	daemons := discoverDaemons(root)
	var reapedRows, skippedRows [][2]string
	for _, action := range PlanReap(daemons, false) {
		socket := action.Daemon.SocketPath
		pid := action.Daemon.PID
		switch action.Kind {
		case ReapSkip:
			skippedRows = append(skippedRows, [2]string{socket, action.Reason})
		case ReapRemoveFile:
			if ProbeDaemon(socket).Reachable {
				skippedRows = append(skippedRows, [2]string{socket, "now reachable; not removing socket file"})
			} else if removeSocketFile(socket) {
				reapedRows = append(reapedRows, [2]string{socket, "removed stale socket file"})
			} else {
				skippedRows = append(skippedRows, [2]string{socket, "could not remove socket file"})
			}
		case ReapKill:
			if ProbeDaemon(socket).Reachable {
				applyReap(reapReachableDaemon(socket, pid), socket, &reapedRows, &skippedRows)
			} else {
				killDaemon(uint32OrZero(pid))
				_ = removeSocketFile(socket)
				reapedRows = append(reapedRows, [2]string{socket, fmt.Sprintf("killed unreachable daemon (pid %d)", uint32OrZero(pid))})
			}
		case ReapShutdown:
			applyReap(reapReachableDaemon(socket, pid), socket, &reapedRows, &skippedRows)
		}
	}
	if jsonOutput {
		fmt.Println(reapReportJSON(reapedRows, skippedRows))
	} else {
		printReapReport(reapedRows, skippedRows)
	}
	return 0
}
func uint32OrZero(pid *int) uint32 {
	if pid == nil || *pid <= 0 {
		return 0
	}
	return uint32(*pid)
}
func reapReachableDaemon(socket string, pid *int) StopOutcome {
	probe := ProbeDaemon(socket)
	if !probe.Reachable {
		return skipped("no longer reachable")
	}
	if probe.SessionCount == nil || *probe.SessionCount != 0 {
		count := "unknown"
		if probe.SessionCount != nil {
			count = fmt.Sprint(*probe.SessionCount)
		}
		return skipped(fmt.Sprintf("now has %s session(s)", count))
	}
	if shutdownDaemon(socket, false) {
		suffix := ""
		if pid != nil {
			suffix = fmt.Sprintf(" (pid %d)", *pid)
		}
		return reaped("stopped idle background service" + suffix)
	}
	return skipped("shutdown request failed")
}
func applyReap(out StopOutcome, socket string, reapedRows, skippedRows *[][2]string) {
	if out.Reaped {
		*reapedRows = append(*reapedRows, [2]string{socket, out.Text})
	} else {
		*skippedRows = append(*skippedRows, [2]string{socket, out.Text})
	}
}

// RunShutdownAll asks for confirmation, then stops only services in root.
func RunShutdownAll(jsonOutput, force bool, root DaemonStateRoot) int {
	daemons := discoverDaemons(root)
	plan := PlanShutdownConfirmation(len(daemons), jsonOutput, force, isStdinTTY())
	switch plan {
	case ShutdownConfirmationJSONError:
		failed := make([][2]string, 0, len(daemons))
		for _, d := range daemons {
			failed = append(failed, [2]string{d.SocketPath, `confirmation required; use "beehive shutdown --force --json"`})
		}
		fmt.Println(shutdownReportJSON(nil, failed))
		return 1
	case ShutdownConfirmationTTYError:
		fmt.Fprintln(os.Stderr, `Error: Shutdown requires confirmation in an interactive terminal. Use "beehive shutdown --force".`)
		return 1
	case ShutdownConfirmationPrompt:
		if !promptYesNo("Stop every agent and background service? Active work will be interrupted.") {
			fmt.Println("[2mShutdown cancelled.[22m")
			return 0
		}
	}
	return runShutdownConverging(jsonOutput, force, root)
}
func isStdinTTY() bool {
	info, e := os.Stdin.Stat()
	return e == nil && info.Mode()&os.ModeCharDevice != 0
}
func runShutdownConverging(jsonOutput, force bool, root DaemonStateRoot) int {
	var stopped, failed [][2]string
	handled := make(map[uint32]struct{})
	daemons := discoverDaemons(root)
	actions := PlanShutdownAll(daemons, force)
	order := func(k ReapActionKind) int {
		switch k {
		case ReapShutdown:
			return 0
		case ReapRemoveFile:
			return 1
		case ReapKill:
			return 2
		case ReapSkip:
			return 3
		}
		return 4
	}
	sort.SliceStable(actions, func(i, j int) bool { return order(actions[i].Kind) < order(actions[j].Kind) })
	agentDir := root.AgentDir
	if agentDir == "" {
		agentDir = root.Path
	}
	for _, action := range actions {
		socket := action.Daemon.SocketPath
		pid := action.Daemon.PID
		if pid != nil && *pid > 0 {
			if _, exists := handled[uint32(*pid)]; exists {
				_ = removeSocketFile(socket)
				stopped = append(stopped, [2]string{socket, fmt.Sprintf("background service already stopped (pid %d)", *pid)})
				if force {
					for _, reason := range forceStopTrackedWorkers(socket, agentDir) {
						failed = append(failed, [2]string{socket, reason})
					}
				}
				continue
			}
		}
		switch action.Kind {
		case ReapSkip:
			failed = append(failed, [2]string{socket, action.Reason})
		case ReapRemoveFile:
			if ProbeDaemon(socket).Reachable {
				applyStop(stopBackgroundService(socket, pid, handled, force), socket, &stopped, &failed)
			} else if removeSocketFile(socket) {
				stopped = append(stopped, [2]string{socket, "removed stale socket file"})
			} else {
				failed = append(failed, [2]string{socket, "could not remove socket file"})
			}
		case ReapKill:
			if ProbeDaemon(socket).Reachable {
				applyStop(stopBackgroundService(socket, pid, handled, force), socket, &stopped, &failed)
			} else if pid != nil && *pid > 0 && isDaemonProcessListening(uint32(*pid), socket, root) {
				applyStop(verifiedForceKill(uint32(*pid), socket, fmt.Sprintf("killed unreachable background service (pid %d)", *pid), handled), socket, &stopped, &failed)
			} else {
				_ = removeSocketFile(socket)
				stopped = append(stopped, [2]string{socket, "background service already stopped"})
			}
		case ReapShutdown:
			applyStop(stopBackgroundService(socket, pid, handled, force), socket, &stopped, &failed)
		}
		if force && action.Kind != ReapSkip {
			for _, reason := range forceStopTrackedWorkers(socket, agentDir) {
				failed = append(failed, [2]string{socket, reason})
			}
		}
	}
	if force {
		terminateVerifiedResiduals(root, &stopped, &failed, handled)
	}
	if jsonOutput {
		fmt.Println(shutdownReportJSON(stopped, failed))
	} else {
		printShutdownReport(stopped, failed)
	}
	if len(failed) > 0 {
		return 1
	}
	return 0
}
func applyStop(out StopOutcome, socket string, stopped, failed *[][2]string) {
	if out.Reaped {
		*stopped = append(*stopped, [2]string{socket, out.Text})
	} else {
		*failed = append(*failed, [2]string{socket, out.Text})
	}
}
func stopBackgroundService(socket string, pid *int, handled map[uint32]struct{}, force bool) StopOutcome {
	if shutdownDaemon(socket, force) {
		if pid != nil && *pid > 0 {
			handled[uint32(*pid)] = struct{}{}
		}
		suffix := ""
		if pid != nil {
			suffix = fmt.Sprintf(" (pid %d)", *pid)
		}
		return reaped("stopped background service" + suffix)
	}
	if !ProbeDaemon(socket).Reachable {
		_ = removeSocketFile(socket)
		return reaped("background service already stopped")
	}
	if pid == nil || *pid <= 0 {
		return skipped("still listening but no pid to kill")
	}
	if !force {
		return skipped("did not stop gracefully; retry with --force")
	}
	return verifiedForceKill(uint32(*pid), socket, fmt.Sprintf("force-killed unresponsive background service (pid %d)", *pid), handled)
}
func verifiedForceKill(pid uint32, socket, success string, handled map[uint32]struct{}) StopOutcome {
	if !forceKillDaemon(pid) {
		return skipped(fmt.Sprintf("could not safely stop daemon (pid %d); it survived SIGKILL", pid))
	}
	handled[pid] = struct{}{}
	_ = removeSocketFile(socket)
	return reaped(success)
}
func shutdownDaemon(socket string, force bool) bool {
	client, e := ConnectDaemonProbe(socket)
	if e != nil {
		return false
	}
	defer client.Close()
	if _, e = client.WaitForHello(1500 * time.Millisecond); e == nil {
		_, _ = client.RequestWithTimeout(map[string]any{"type": "shutdown", "force": force}, 1500*time.Millisecond)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !ProbeDaemon(socket).Reachable {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}
func promptYesNo(message string) bool {
	fmt.Printf("%s [y/N] ", message)
	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && answer == "" {
		return false
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

type actionEntry struct {
	SocketPath string `json:"socketPath"`
	Action     string `json:"action"`
}
type reasonEntry struct {
	SocketPath string `json:"socketPath"`
	Reason     string `json:"reason"`
}
type reapReport struct {
	Reaped  []actionEntry `json:"reaped"`
	Skipped []reasonEntry `json:"skipped"`
}
type shutdownReport struct {
	Stopped []actionEntry `json:"stopped"`
	Failed  []reasonEntry `json:"failed"`
}

func actionEntries(rows [][2]string) []actionEntry {
	out := make([]actionEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, actionEntry{r[0], r[1]})
	}
	return out
}
func reasonEntries(rows [][2]string) []reasonEntry {
	out := make([]reasonEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, reasonEntry{r[0], r[1]})
	}
	return out
}
func reapReportJSON(reapedRows, skippedRows [][2]string) string {
	b, e := json.MarshalIndent(reapReport{actionEntries(reapedRows), reasonEntries(skippedRows)}, "", "  ")
	if e != nil {
		return "{}"
	}
	return string(b)
}
func shutdownReportJSON(stopped, failed [][2]string) string {
	b, e := json.MarshalIndent(shutdownReport{actionEntries(stopped), reasonEntries(failed)}, "", "  ")
	if e != nil {
		return "{}"
	}
	return string(b)
}
func printReapReport(reapedRows, skippedRows [][2]string) {
	if len(reapedRows) == 0 && len(skippedRows) == 0 {
		fmt.Println("No background services found.")
		return
	}
	for _, r := range reapedRows {
		fmt.Println(paintCLI("32", fmt.Sprintf("reaped %s: %s", r[0], r[1])))
	}
	for _, r := range skippedRows {
		fmt.Println(paintCLI("2", fmt.Sprintf("kept   %s: %s", r[0], r[1])))
	}
}
func printShutdownReport(stopped, failed [][2]string) {
	if len(stopped) == 0 && len(failed) == 0 {
		fmt.Println("No background services found.")
		return
	}
	for _, r := range stopped {
		fmt.Println(paintCLI("32", fmt.Sprintf("stopped %s: %s", r[0], r[1])))
	}
	for _, r := range failed {
		fmt.Println(paintCLI("31", fmt.Sprintf("failed  %s: %s", r[0], r[1])))
	}
}
func StopDiscoveredDaemon(d DaemonInfo, force bool) error {
	if d.Status == DaemonOrphanFile {
		if !removeSocketFile(d.SocketPath) {
			return fmt.Errorf("could not remove socket file")
		}
		return nil
	}
	if d.Status != DaemonUnreachable || !force || d.PID == nil {
		return fmt.Errorf("daemon is not a safe force-stop target")
	}
	if err := KillDaemon(*d.PID); err != nil {
		return err
	}
	_ = removeSocketFile(d.SocketPath)
	return nil
}
