package core

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestKernelStderrLogIsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes are not enforced on Windows")
	}
	path := filepath.Join(t.TempDir(), "kernel-stderr.log")
	log, err := NewInner(KernelManagerOptions{}).openStderrLogAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.file.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("stderr log mode = %#o, want 0600", got)
	}
}

func TestKernelStderrLogRotationRestrictsOldFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes are not enforced on Windows")
	}
	path := filepath.Join(t.TempDir(), "kernel-stderr.log")
	original := make([]byte, int(MaxKernelStderrLogBytes)+1)
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	log, err := NewInner(KernelManagerOptions{}).openStderrLogAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.file.Close(); err != nil {
		t.Fatal(err)
	}
	oldPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".log.old"
	oldInfo, err := os.Stat(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := oldInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("rotated stderr log mode = %#o, want 0600", got)
	}
	currentInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if currentInfo.Size() != 0 {
		t.Fatalf("rotated current log size = %d, want 0", currentInfo.Size())
	}
}

func TestKernelSpawnEnvRemovesPythonOverridesAfterMergingOptions(t *testing.T) {
	t.Setenv("PYTHONPATH", "inherited-pythonpath")
	t.Setenv("PYTHONHOME", "inherited-pythonhome")
	env := kernelSpawnEnv(map[string]string{
		"PYTHONPATH":                "option-pythonpath",
		"PYTHONHOME":                "option-pythonhome",
		"BEEHIVE_WEBSEARCH_API_KEY": "preserved-option",
	})
	for _, name := range []string{"PYTHONPATH", "PYTHONHOME"} {
		if _, ok := env[name]; ok {
			t.Errorf("%s survived kernel environment sanitization", name)
		}
	}
	if got := env["BEEHIVE_WEBSEARCH_API_KEY"]; got != "preserved-option" {
		t.Fatalf("unrelated option environment value = %q", got)
	}
	if env["BEEHIVE_KERNEL_OWNER_PID"] == "" {
		t.Fatal("kernel owner PID was not set")
	}
}

type protocolReaderFunc func([]byte) (int, error)

func (f protocolReaderFunc) Read(p []byte) (int, error) { return f(p) }

func TestMalformedProtocolFrameConsumesReadyBeforeSubsequentFrames(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	ready := make(chan ProtocolReadyResult, 1)
	i.guarded.lifecycle.startingMut().readyTx = ready
	step := 0
	reader := protocolReaderFunc(func(p []byte) (int, error) {
		switch step {
		case 0:
			step++
			return copy(p, "not json\n"), nil
		case 1:
			step++
			result := <-ready
			if result.err == nil {
				t.Fatal("malformed frame did not fail startup")
			}
			return copy(p, "{\"event\":\"ready\",\"protocol\":3}\n"), nil
		default:
			return 0, io.EOF
		}
	})
	i.readProtocol(reader, i.currentGeneration())
	select {
	case result := <-ready:
		t.Fatalf("ready delivered after malformed frame: %#v", result)
	default:
	}
}

func TestProtocolEOFDoesNotDeliverUnterminatedReady(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	ready := make(chan ProtocolReadyResult, 1)
	i.guarded.lifecycle.startingMut().readyTx = ready
	i.readProtocol(strings.NewReader(`{"event":"ready","protocol":3}`), i.currentGeneration())
	select {
	case result := <-ready:
		t.Fatalf("unterminated ready delivered at EOF: %#v", result)
	default:
	}
}
