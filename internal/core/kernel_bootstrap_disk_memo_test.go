package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiskMemoWriteHitAndInvalidate(t *testing.T) {
	path := filepath.Join(t.TempDir(), DiskMemoFile)
	DiskMemoWrite(path, "one")
	if !DiskMemoHit(path, "one") || DiskMemoHit(path, "two") {
		t.Fatal("memo hit mismatch")
	}
	if !DiskMemoInvalidate(path) || DiskMemoHit(path, "one") {
		t.Fatal("invalidation failed")
	}
	if e := os.WriteFile(path, []byte(`{"schema":1,"keys":["one"]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if DiskMemoHit(path, "one") {
		t.Fatal("old schema hit")
	}
}
