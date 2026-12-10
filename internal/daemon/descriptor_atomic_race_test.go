package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestDescriptorAtomicWriteDoesNotClobberConcurrentTempFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "worker.json")
	other := filepath.Join(dir, "worker.tmp-"+strconv.Itoa(os.Getpid()))
	if err := os.WriteFile(other, []byte("other writer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkerDescriptorAtomic(target, []byte("descriptor"), false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(other)
	if err != nil || string(got) != "other writer" {
		t.Fatalf("other writer temp = %q, %v", got, err)
	}
}
