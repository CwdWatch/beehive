package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

var workerTestRuntime struct {
	sync.Once
	root        string
	venv        string
	err         error
	unavailable bool
}

// configureWorkerTestRuntime gives real workers the runtime from this checkout,
// without modifying the configured shared kernel environment.
func configureWorkerTestRuntime(t *testing.T) {
	t.Helper()
	workerTestRuntime.Do(func() {
		base := core.KernelVenvDir()
		if python := os.Getenv("BEEHIVE_KERNEL_PYTHON"); python != "" {
			candidate := filepath.Dir(filepath.Dir(python))
			if _, err := os.Stat(filepath.Join(candidate, "pyvenv.cfg")); err == nil {
				base = candidate
			}
		}
		if os.Getenv("BEEHIVE_KERNEL_VENV") == "" && os.Getenv("BEEHIVE_KERNEL_PYTHON") == "" {
			if _, err := os.Stat(filepath.Join(base, "pyvenv.cfg")); err != nil {
				data := os.Getenv("XDG_DATA_HOME")
				if data == "" {
					if home, err := os.UserHomeDir(); err == nil {
						data = filepath.Join(home, ".local", "share")
					}
				}
				if data != "" {
					base = filepath.Join(data, "beehive", "kernel-venv")
				}
			}
		}
		if _, err := os.Stat(filepath.Join(base, "pyvenv.cfg")); err != nil {
			workerTestRuntime.unavailable = true
			workerTestRuntime.err = fmt.Errorf("no base kernel venv at %s: %w", base, err)
			return
		}
		root, err := os.MkdirTemp("", "beehive-worker-runtime-*")
		if err != nil {
			workerTestRuntime.err = err
			return
		}
		workerTestRuntime.root = root
		venv := filepath.Join(root, "venv")
		if err := os.Mkdir(venv, 0700); err != nil {
			workerTestRuntime.err = err
			return
		}
		if output, err := exec.Command("cp", "-a", base+string(os.PathSeparator)+".", venv).CombinedOutput(); err != nil {
			workerTestRuntime.err = fmt.Errorf("copy kernel venv: %w: %s", err, output)
			return
		}
		sites, err := filepath.Glob(filepath.Join(venv, "lib", "python*", "site-packages"))
		if err != nil || len(sites) != 1 {
			workerTestRuntime.err = fmt.Errorf("find kernel site-packages in %s: found %v: %v", venv, sites, err)
			return
		}
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			workerTestRuntime.err = fmt.Errorf("locate checkout runtime")
			return
		}
		source := filepath.Join(filepath.Dir(file), "..", "..", "beehive-runtime", "src", "rlm")
		target := filepath.Join(sites[0], "rlm")
		if err := os.RemoveAll(target); err != nil {
			workerTestRuntime.err = err
			return
		}
		if err := os.Mkdir(target, 0700); err != nil {
			workerTestRuntime.err = err
			return
		}
		if output, err := exec.Command("rsync", "-a", "--delete", source+string(os.PathSeparator), target+string(os.PathSeparator)).CombinedOutput(); err != nil {
			workerTestRuntime.err = fmt.Errorf("install checkout kernel runtime: %w: %s", err, output)
			return
		}
		workerTestRuntime.venv = venv
	})
	if workerTestRuntime.unavailable {
		t.Skipf("real-worker tests need a base kernel venv: %v", workerTestRuntime.err)
	}
	if workerTestRuntime.err != nil {
		t.Fatalf("prepare real-worker kernel runtime: %v", workerTestRuntime.err)
	}
	t.Setenv("BEEHIVE_KERNEL_VENV", workerTestRuntime.venv)
	t.Setenv("BEEHIVE_KERNEL_PYTHON", filepath.Join(workerTestRuntime.venv, "bin", "python"))
}
