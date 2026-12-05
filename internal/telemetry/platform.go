package telemetry

import (
	"os"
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
	build := "release"
	if buildVersion() == "" || buildVersion() == "unknown" {
		build = "development"
	} else if strings.Contains(buildVersion(), "-") && strings.Contains(buildVersion(), "beta") {
		build = "prerelease"
	}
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
	platformFidelity.libc = "none"
	if runtime.GOOS == "linux" {
		platformFidelity.libc = "glibc"
		if strings.Contains(strings.ToLower(runtime.Version()), "musl") {
			platformFidelity.libc = "musl"
		}
	}
	platformFidelity.libcVersion = unknown
	if runtime.GOOS == "linux" && platformFidelity.libc == "glibc" {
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
	platformFidelity.osRelease = unknown
	if data, err := readPrefix("/proc/sys/kernel/osrelease", 4096); err == nil {
		platformFidelity.osRelease = sanitizeVersion(data)
	}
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
	n, err := f.Read(b)
	if err != nil && n == 0 {
		return "", err
	}
	return string(b[:n]), nil
}
func glibcBannerVersion(library []byte) string {
	marker := []byte("release version ")
	i := strings.Index(string(library), string(marker))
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
	return strings.TrimRight(b.String(), ".")
}
func sanitizeVersion(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return unknown
	}
	if len(value) > maxVersionLength {
		value = value[:maxVersionLength]
	}
	return value
}
func buildVersion() string { return Version() }
