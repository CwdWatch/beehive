package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"
)

type DaemonStateRoot struct {
	Path              string
	AgentDir          string
	SocketDir         *string
	DefaultSocketPath string
}
type PidSource string

const (
	PidSourceListener PidSource = "listener"
	PidSourceHello    PidSource = "hello"
)

type ProbeResult struct {
	Version                  *string
	ProtocolVersion          *uint64
	SchemaID                 *string
	BuildID                  *string
	ExecutablePath           *string
	SessionCount             *int
	SupervisorPID            *uint32
	SupervisorProcessStartID *string
	Reachable                bool
}

// CurrentStateRoot resolves the same socket and agent directory used by CLI modes.
func CurrentStateRoot() DaemonStateRoot {
	socket := DefaultDaemonSocketPath()
	agentDir := GetAgentDir()
	var socketDir *string
	if socket == daemon.DefaultDaemonSocketPath() {
		dir := daemon.DaemonSocketDir()
		socketDir = &dir
	}
	return DaemonStateRoot{Path: agentDir, AgentDir: agentDir, SocketDir: socketDir, DefaultSocketPath: socket}
}
func stateRootMatches(root DaemonStateRoot, socket string) bool {
	if socket == root.DefaultSocketPath {
		return true
	}
	if root.SocketDir != nil && filepath.Clean(filepath.Dir(socket)) == filepath.Clean(*root.SocketDir) {
		return true
	}
	agent := root.AgentDir
	if agent == "" {
		agent = root.Path
	}
	return inside(filepath.Dir(socket), agent)
}
func inside(directory, parent string) bool {
	if directory == "" || parent == "" {
		return false
	}
	rel, e := filepath.Rel(parent, directory)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
func StateRootMatches(root DaemonStateRoot, socket string) bool {
	return stateRootMatches(root, socket)
}
func isWorkerSocketPath(socket, socketDir string) bool {
	if filepath.Clean(filepath.Dir(socket)) != filepath.Clean(socketDir) {
		return false
	}
	name := filepath.Base(socket)
	return strings.HasPrefix(name, "worker-") && filepath.Ext(name) == ".sock"
}
func scanListeningDaemons(root DaemonStateRoot) []DiscoveredDaemonProcess {
	return scanListeningDaemonsApp(root, AppName)
}
func scanListeningDaemonsApp(root DaemonStateRoot, app string) []DiscoveredDaemonProcess {
	var result []DiscoveredDaemonProcess
	workerDir := daemon.DaemonSocketDir()
	for _, p := range ScanListeningDaemons(app) {
		if stateRootMatches(root, p.SocketPath) && !isWorkerSocketPath(p.SocketPath, workerDir) {
			result = append(result, p)
		}
	}
	return result
}
func isDaemonProcessListening(pid uint32, socket string, root DaemonStateRoot) bool {
	for _, p := range scanListeningDaemons(root) {
		if p.PID == pid && filepath.Clean(p.SocketPath) == filepath.Clean(socket) {
			return true
		}
	}
	return false
}
func DiscoverDaemonSocketFiles(root string) []string {
	entries, e := os.ReadDir(root)
	if e != nil {
		return nil
	}
	var sockets []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		nested, e := os.ReadDir(filepath.Join(root, entry.Name()))
		if e == nil {
			for _, child := range nested {
				path := filepath.Join(root, entry.Name(), child.Name())
				if isSocketFile(path) {
					sockets = append(sockets, path)
				}
			}
		}
	}
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		if isSocketFile(path) {
			sockets = append(sockets, path)
		}
	}
	sort.Strings(sockets)
	return sockets
}
func DefaultDaemonSocketPath() string {
	if p := os.Getenv(EnvDaemonSocket); p != "" {
		return ExpandTildePath(p)
	}
	return daemon.DefaultDaemonSocketPath()
}
func scanSocketDir(socketDir *string) []string {
	if socketDir == nil {
		return nil
	}
	entries, e := os.ReadDir(*socketDir)
	if e != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		path := filepath.Join(*socketDir, entry.Name())
		if isSocketFile(path) {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}
func isSocketFile(path string) bool {
	info, e := os.Lstat(path)
	return e == nil && info.Mode()&os.ModeSocket != 0
}

// ProbeDaemon reads daemon identity and session count with bounded protocol waits.
func ProbeDaemon(socket string) ProbeResult {
	client, e := ConnectDaemonProbe(socket)
	if e != nil {
		return ProbeResult{}
	}
	defer client.Close()
	probe := ProbeResult{Reachable: true}
	hello, e := client.WaitForHello(daemonHelloTimeout)
	if e == nil {
		decodeProbeHello(&probe, hello)
	}
	if e != nil {
		return probe
	}
	response, e := client.RequestWithTimeout(map[string]any{"type": "list"}, daemonRequestTimeout)
	if e == nil {
		probe.SessionCount = decodeProbeSessionCount(response)
	}
	return probe
}
func decodeProbeValue[T any](raw json.RawMessage) *T {
	var value *T
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func decodeProbeHello(probe *ProbeResult, hello json.RawMessage) {
	var h map[string]json.RawMessage
	if json.Unmarshal(hello, &h) != nil {
		return
	}
	probe.Version = decodeProbeValue[string](h["appVersion"])
	probe.SchemaID = decodeProbeValue[string](h["schemaId"])
	probe.SupervisorPID = decodeProbeValue[uint32](h["supervisorPid"])
	probe.SupervisorProcessStartID = decodeProbeValue[string](h["supervisorProcessStartId"])
	var protocol map[string]json.RawMessage
	_ = json.Unmarshal(h["protocol"], &protocol)
	probe.ProtocolVersion = decodeProbeValue[uint64](protocol["version"])
	var runtime map[string]json.RawMessage
	_ = json.Unmarshal(h["runtime"], &runtime)
	probe.BuildID = decodeProbeValue[string](runtime["buildId"])
	for _, key := range []string{"launcherPath", "entrypointPath", "executablePath"} {
		if path := decodeProbeValue[string](runtime[key]); path != nil {
			probe.ExecutablePath = path
			break
		}
	}
}

func decodeProbeSessionCount(response json.RawMessage) *int {
	var r struct {
		Success bool `json:"success"`
		Data    struct {
			Sessions json.RawMessage `json:"sessions"`
		} `json:"data"`
	}
	if json.Unmarshal(response, &r) != nil || !r.Success {
		return nil
	}
	var sessions []json.RawMessage
	if json.Unmarshal(r.Data.Sessions, &sessions) != nil || sessions == nil {
		return nil
	}
	n := len(sessions)
	return &n
}

func classifyReachable(p ProbeResult) DaemonStatus {
	if p.ProtocolVersion != nil && *p.ProtocolVersion == types.DaemonProtocolVersion && p.SchemaID != nil && *p.SchemaID == types.DaemonSchemaID && p.Version != nil && *p.Version == PackagedVersion() {
		return DaemonCurrent
	}
	return DaemonStale
}
func verifyHelloSupervisorPID(pid *uint32, expected *string) *uint32 {
	if pid == nil || *pid == 0 || !types.IsProcessAlive(*pid) {
		return nil
	}
	if expected != nil {
		actual := types.ProcessStartID(*pid)
		if actual == nil || *actual != *expected {
			return nil
		}
	}
	return pid
}
func DiscoverDaemons(root DaemonStateRoot) []DaemonInfo {
	return discoverDaemonsWithApp(root, runtime.GOOS == "windows", AppName)
}
func discoverDaemons(root DaemonStateRoot) []DaemonInfo { return DiscoverDaemons(root) }
func discoverDaemonsWith(root DaemonStateRoot, namedPipes bool) []DaemonInfo {
	return discoverDaemonsWithApp(root, namedPipes, AppName)
}
func discoverDaemonsWithApp(root DaemonStateRoot, namedPipes bool, app string) []DaemonInfo {
	processBySocket := make(map[string]DiscoveredDaemonProcess)
	for _, p := range scanListeningDaemonsApp(root, app) {
		processBySocket[filepath.Clean(p.SocketPath)] = p
	}
	tracked := findAllTrackedWorkers(root.AgentDir)
	workerSockets := make(map[string]bool)
	for _, w := range tracked {
		workerSockets[filepath.Clean(w.SupervisorSocketPath)] = true
	}
	var sockets []string
	if root.SocketDir != nil {
		for _, s := range scanSocketDir(root.SocketDir) {
			if !isWorkerSocketPath(s, *root.SocketDir) {
				sockets = append(sockets, s)
			}
		}
	}
	if isSocketFile(root.DefaultSocketPath) {
		sockets = append(sockets, root.DefaultSocketPath)
	}
	for s := range processBySocket {
		sockets = append(sockets, s)
	}
	for s := range workerSockets {
		sockets = append(sockets, s)
	}
	if namedPipes {
		sockets = append(sockets, root.DefaultSocketPath)
	}
	unique := make(map[string]bool)
	filtered := sockets[:0]
	for _, s := range sockets {
		clean := filepath.Clean(s)
		if stateRootMatches(root, clean) && !unique[clean] {
			unique[clean] = true
			filtered = append(filtered, clean)
		}
	}
	sockets = filtered
	infos := make([]DaemonInfo, 0, len(sockets))
	for _, socket := range sockets {
		proc, hasProc := processBySocket[socket]
		probe := ProbeDaemon(socket)
		var pid *int
		source := PidSourceHello
		if hasProc {
			v := int(proc.PID)
			pid = &v
			source = PidSourceListener
		} else if verified := verifyHelloSupervisorPID(probe.SupervisorPID, probe.SupervisorProcessStartID); verified != nil {
			v := int(*verified)
			pid = &v
		}
		hasWorkers := workerSockets[socket]
		status := DaemonOrphanFile
		if probe.Reachable {
			status = classifyReachable(probe)
		} else if hasProc || hasWorkers {
			status = DaemonUnreachable
		} else if namedPipes {
			continue
		}
		var uptime *uint64
		if hasProc {
			uptime = proc.UptimeSeconds
		}
		var pidSource *PidSource
		if pid != nil {
			pidSource = &source
		}
		var trackedWorkers *bool
		if hasWorkers {
			yes := true
			trackedWorkers = &yes
		}
		infos = append(infos, DaemonInfo{SocketPath: socket, PID: pid, UptimeSeconds: uptime, Version: valueString(probe.Version), ProtocolVersion: probe.ProtocolVersion, SchemaID: valueString(probe.SchemaID), BuildID: valueString(probe.BuildID), ExecutablePath: valueString(probe.ExecutablePath), PidSource: pidSource, SessionCount: probe.SessionCount, Status: status, IsDefault: socket == root.DefaultSocketPath, HasTrackedWorkers: trackedWorkers})
	}
	sortDaemons(infos)
	return infos
}
func valueString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func sortDaemons(infos []DaemonInfo) {
	rank := func(s DaemonStatus) int {
		switch s {
		case DaemonCurrent:
			return 0
		case DaemonStale:
			return 1
		case DaemonUnreachable:
			return 2
		case DaemonOrphanFile:
			return 3
		}
		return 4
	}
	sort.Slice(infos, func(i, j int) bool {
		a, b := infos[i], infos[j]
		if a.IsDefault != b.IsDefault {
			return a.IsDefault
		}
		if rank(a.Status) != rank(b.Status) {
			return rank(a.Status) < rank(b.Status)
		}
		return a.SocketPath < b.SocketPath
	})
}
func evaluateShutdownQuietPeriod(nowMS uint64, quietSinceMS *uint64) bool {
	return quietSinceMS != nil && nowMS >= *quietSinceMS && nowMS-*quietSinceMS >= 1000
}
func DiscoverDaemonInfos(app, root, defaultSocket string) []DaemonInfo {
	state := DaemonStateRoot{Path: root, AgentDir: root, DefaultSocketPath: defaultSocket}
	return discoverDaemonsWithApp(state, false, app)
}
