package telemetry

import (
	"debug/elf"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
)

const SchemaVersion uint64 = 2
const SchemaRevision uint64 = 3
const unknown = "unknown"
const maxVersionLength = 64

var fidelityOnce sync.Once
var platformFidelity struct{ libc, libcVersion, cpuBaseline, osRelease, osProductVersion string }

func BaseProperties(executionMode string) Properties {
	fidelityOnce.Do(detectFidelity)
	osfam := runtime.GOOS
	if osfam == "darwin" {
		osfam = "darwin"
	} else if osfam == "windows" {
		osfam = "win32"
	}
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	case "386":
		arch = "ia32"
	case "ppc64":
		arch = "ppc64"
	case "loong64":
		arch = "loong64"
	}
	build := buildChannel(false, buildVersion())
	origin := strings.TrimSpace(os.Getenv("BEEHIVE_TELEMETRY_ORIGIN"))
	if origin != "internal" && origin != "test" {
		if executionMode == "interactive" {
			origin = "interactive"
		} else {
			origin = "automated"
		}
	}
	p := NewProperties()
	p.Set("version", Version())
	p.Set("schema_version", SchemaVersion)
	p.Set("build_channel", build)
	p.Set("workload_origin", origin)
	p.Set("schema_revision", SchemaRevision)
	p.Set("os_family", osfam)
	p.Set("architecture", arch)
	p.Set("install_method", "binary")
	p.Set("execution_mode", executionMode)
	p.Set("libc", platformFidelity.libc)
	p.Set("libc_version", platformFidelity.libcVersion)
	p.Set("cpu_baseline", platformFidelity.cpuBaseline)
	p.Set("os_release", platformFidelity.osRelease)
	p.Set("os_product_version", platformFidelity.osProductVersion)
	return p
}

func detectFidelity() {
	targetEnv := "gnu"
	if runtime.GOOS == "linux" {
		targetEnv = detectLibcTargetEnv()
	}
	platformFidelity.libc = detectLibc(runtime.GOOS, targetEnv)
	platformFidelity.libcVersion = unknown
	if platformFidelity.libc == "glibc" {
		if maps, err := readPrefix("/proc/self/maps", 1<<20); err == nil {
			for _, line := range strings.Split(maps, "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 6 && strings.HasSuffix(fields[5], "/libc.so.6") {
					if data, err := os.ReadFile(fields[5]); err == nil {
						platformFidelity.libcVersion = glibcBannerVersion(data)
					}
					break
				}
			}
		}
	}
	platformFidelity.cpuBaseline = "not_applicable"
	if runtime.GOARCH == "amd64" {
		platformFidelity.cpuBaseline = unknown
		if runtime.GOOS == "linux" {
			if cpu, err := readPrefix("/proc/cpuinfo", 16384); err == nil {
				for _, line := range strings.Split(cpu, "\n") {
					if strings.HasPrefix(line, "flags") {
						parts := strings.SplitN(line, ":", 2)
						if len(parts) == 2 {
							platformFidelity.cpuBaseline = "no_avx2"
							for _, flag := range strings.Fields(parts[1]) {
								if flag == "avx2" {
									platformFidelity.cpuBaseline = "avx2"
									break
								}
							}
						}
						break
					}
				}
			}
		} else if runtime.GOOS == "darwin" {
			platformFidelity.cpuBaseline = "avx2_assumed"
		}
	}
	platformFidelity.osRelease = sanitizeVersion(detectOSRelease())
	if runtime.GOOS == "darwin" {
		if data, err := readPrefix("/System/Library/CoreServices/SystemVersion.plist", 4096); err == nil {
			if i := strings.Index(data, "<key>ProductVersion</key>"); i >= 0 {
				rest := data[i+len("<key>ProductVersion</key>"):]
				a := strings.Index(rest, "<string>")
				if a >= 0 {
					rest = rest[a+len("<string>"):]
					if b := strings.Index(rest, "</string>"); b >= 0 {
						platformFidelity.osProductVersion = sanitizeVersion(rest[:b])
					}
				}
			}
		}
	}
	if platformFidelity.osProductVersion == "" {
		platformFidelity.osProductVersion = unknown
	}
}

func readPrefix(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b := make([]byte, limit)
	n, err := io.ReadFull(f, b)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	return string(b[:n]), nil
}
func glibcBannerVersion(library []byte) string {
	marker := "release version "
	i := strings.Index(string(library), marker)
	if i < 0 {
		return unknown
	}
	tail := library[i+len(marker):]
	var b strings.Builder
	for _, c := range tail[:min(len(tail), 16)] {
		if (c >= '0' && c <= '9') || c == '.' {
			b.WriteByte(c)
		} else {
			break
		}
	}
	version := strings.TrimRight(b.String(), ".")
	if version == "" {
		return unknown
	}
	return version
}
func sanitizeVersion(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return unknown
	}
	return string([]rune(value)[:min(len([]rune(value)), maxVersionLength)])
}
func buildVersion() string { return Version() }

func buildChannel(debug bool, version string) string {
	if debug || version == "" || version == unknown || version == "0.0.0" {
		return "development"
	}
	if strings.Contains(version, "-") && strings.Contains(version, "beta") {
		return "prerelease"
	}
	return "release"
}

func detectLibc(goos, targetEnv string) string {
	if goos != "linux" {
		return "none"
	}
	if targetEnv == "musl" {
		return "musl"
	}
	return "glibc"
}

func detectLibcTargetEnv() string {
	maps, _ := readPrefix("/proc/self/maps", 1<<20)
	interpreter := executableInterpreter()
	_, alpine := os.Stat("/etc/alpine-release")
	return inferLibcTargetEnv(maps, interpreter, alpine == nil)
}

func inferLibcTargetEnv(maps, interpreter string, alpine bool) string {
	loaded := strings.ToLower(maps + "\n" + interpreter)
	if alpine || strings.Contains(loaded, "ld-musl-") || strings.Contains(loaded, "libc.musl") {
		return "musl"
	}
	if strings.Contains(loaded, "libc.so.6") || strings.Contains(loaded, "ld-linux") {
		return "gnu"
	}
	return "gnu"
}

func executableInterpreter() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	binary, err := elf.Open(path)
	if err != nil {
		return ""
	}
	defer binary.Close()
	for _, program := range binary.Progs {
		if program.Type != elf.PT_INTERP {
			continue
		}
		interpreter, err := io.ReadAll(program.Open())
		if err == nil {
			return strings.TrimRight(string(interpreter), "\x00")
		}
	}
	return ""
}

func detectOSRelease() string {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return unknown
	}
	out, err := exec.Command("uname", "-r").Output()
	if err != nil {
		return unknown
	}
	return string(out)
}
