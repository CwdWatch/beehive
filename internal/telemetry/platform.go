package telemetry

import (
	"os"
	"runtime"
	"strings"
)

const SchemaVersion uint64 = 2
const SchemaRevision uint64 = 3

func BaseProperties(executionMode string) Properties {
	osfam := runtime.GOOS
	if osfam == "darwin" {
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
	}
	version := os.Getenv("BEEHIVE_VERSION")
	if version == "" {
		version = "unknown"
	}
	build := "development"
	if strings.Contains(version, "beta") {
		build = "prerelease"
	} else if version != "unknown" {
		build = "release"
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
	p.Set("version", version)
	p.Set("schema_version", SchemaVersion)
	p.Set("build_channel", build)
	p.Set("workload_origin", origin)
	p.Set("schema_revision", SchemaRevision)
	p.Set("os_family", osfam)
	p.Set("architecture", arch)
	p.Set("install_method", "binary")
	p.Set("execution_mode", executionMode)
	p.Set("libc", "unknown")
	p.Set("libc_version", "unknown")
	p.Set("cpu_baseline", "unknown")
	p.Set("os_release", "unknown")
	p.Set("os_product_version", "unknown")
	return p
}
