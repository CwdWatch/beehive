package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type DiscoveredDaemonProcess struct {
	PID           uint32
	SocketPath    string
	UptimeSeconds *uint64
}

func processNameMatches(name, app string) bool {
	return name == app || (len(app) >= 15 && name == app[:15])
}
func NormalizeSocketPath(s string) string {
	p, e := filepath.Abs(s)
	if e != nil {
		return s
	}
	return filepath.Clean(p)
}
func ParseSSListeners(out, app string) []DiscoveredDaemonProcess {
	var ds []DiscoveredDaemonProcess
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[1] != "LISTEN" || !strings.HasPrefix(f[4], "/") {
			continue
		}
		m := strings.Index(line, "users:((\"")
		if m < 0 {
			continue
		}
		r := line[m+len("users:((\""):]
		n := strings.SplitN(r, "\"", 2)[0]
		if !processNameMatches(n, app) {
			continue
		}
		p := strings.Index(r, "pid=")
		if p < 0 {
			continue
		}
		num := r[p+4:]
		i := strings.IndexFunc(num, func(c rune) bool { return c < '0' || c > '9' })
		if i >= 0 {
			num = num[:i]
		}
		v, e := strconv.ParseUint(num, 10, 32)
		if e == nil {
			ds = append(ds, DiscoveredDaemonProcess{uint32(v), NormalizeSocketPath(f[4]), nil})
		}
	}
	return ds
}
func ParseLsofListeners(out string) []DiscoveredDaemonProcess {
	var ds []DiscoveredDaemonProcess
	pid := uint64(0)
	seen := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		if len(l) < 2 {
			continue
		}
		if l[0] == 'p' {
			pid, _ = strconv.ParseUint(l[1:], 10, 32)
		} else if l[0] == 'n' && strings.HasPrefix(l[1:], "/") {
			p := NormalizeSocketPath(l[1:])
			key := fmt.Sprintf("%d:%s", pid, p)
			if pid > 0 && !seen[key] {
				ds = append(ds, DiscoveredDaemonProcess{uint32(pid), p, nil})
				seen[key] = true
			}
		}
	}
	return ds
}
func ParseBeehiveProcessIDs(out, app string) []uint32 {
	var r []uint32
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		p, e := strconv.ParseUint(f[0], 10, 32)
		if e != nil {
			continue
		}
		name := filepath.Base(f[1])
		argv := ""
		if len(f) > 2 {
			argv = filepath.Base(f[2])
		}
		if processNameMatches(name, app) || processNameMatches(argv, app) {
			r = append(r, uint32(p))
		}
	}
	return r
}
func ParsePSEtimes(out string) map[uint32]uint64 {
	r := map[uint32]uint64{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		p, e := strconv.ParseUint(f[0], 10, 32)
		if e != nil {
			continue
		}
		u, e := strconv.ParseUint(f[1], 10, 64)
		if e == nil {
			r[uint32(p)] = u
		}
	}
	return r
}
func MergeDiscovered(groups [][]DiscoveredDaemonProcess) []DiscoveredDaemonProcess {
	m := map[string]DiscoveredDaemonProcess{}
	for _, g := range groups {
		for _, d := range g {
			m[fmt.Sprintf("%d:%s", d.PID, d.SocketPath)] = d
		}
	}
	r := make([]DiscoveredDaemonProcess, 0, len(m))
	for _, d := range m {
		r = append(r, d)
	}
	sort.Slice(r, func(i, j int) bool { return r[i].PID < r[j].PID })
	return r
}
func captureCLI(program string, args ...string) string {
	b, e := exec.Command(program, args...).Output()
	if e != nil {
		return ""
	}
	return string(b)
}
func ScanListeningDaemons(app string) []DiscoveredDaemonProcess {
	out := captureCLI("ss", "-lxp")
	d := ParseSSListeners(out, app)
	if len(d) > 0 {
		return d
	}
	d = ParseLsofListeners(captureCLI("lsof", "-nP", "-F", "pn", "-U", "-a", "-c", app))
	if len(d) > 0 {
		return d
	}
	if _, e := os.Stat("/proc/net/unix"); e == nil {
		return scanProcCLI(app)
	}
	return nil
}
func scanProcCLI(app string) []DiscoveredDaemonProcess {
	data, e := os.ReadFile("/proc/net/unix")
	if e != nil {
		return nil
	}
	owners := map[string]uint32{}
	entries, _ := os.ReadDir("/proc")
	for _, x := range entries {
		pid, e := strconv.ParseUint(x.Name(), 10, 32)
		if e != nil {
			continue
		}
		comm, _ := os.ReadFile("/proc/" + x.Name() + "/comm")
		if !processNameMatches(strings.TrimSpace(string(comm)), app) {
			continue
		}
		fds, _ := os.ReadDir("/proc/" + x.Name() + "/fd")
		for _, fd := range fds {
			target, e := os.Readlink("/proc/" + x.Name() + "/fd/" + fd.Name())
			if e == nil && strings.HasPrefix(target, "socket:[") {
				owners[strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")] = uint32(pid)
			}
		}
	}
	var result []DiscoveredDaemonProcess
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[3] != "00010000" || !strings.HasPrefix(f[7], "/") {
			continue
		}
		if pid := owners[f[6]]; pid > 0 {
			result = append(result, DiscoveredDaemonProcess{pid, NormalizeSocketPath(strings.Join(f[7:], " ")), nil})
		}
	}
	return result
}
