package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDirLockAcquireAndHold(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lock")
	a, e := tryAcquireDirLock(p)
	if e != nil || a != DirLockAcquired {
		t.Fatalf("first acquire=%v err=%v", a, e)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	b, e := tryAcquireDirLock(p)
	if e != nil || b != DirLockHeld {
		t.Fatalf("second acquire=%v err=%v", b, e)
	}
	if e = os.Remove(p); e != nil {
		t.Fatal(e)
	}
	c, e := tryAcquireDirLock(p)
	if e != nil || c != DirLockAcquired {
		t.Fatalf("reacquire=%v err=%v", c, e)
	}
}
func TestStrictPIDRequiresPositiveDecimal(t *testing.T) {
	for _, v := range []string{"", "0", "-1", "12x"} {
		if _, ok := strictPID(v); ok {
			t.Fatalf("accepted %q", v)
		}
	}
	if n, ok := strictPID(" 42\n"); !ok || n != 42 {
		t.Fatalf("strictPID=%d,%v", n, ok)
	}
}
