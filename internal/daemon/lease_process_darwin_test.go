package daemon

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestDarwinLeaseIdentityMatchesPersistedPSFormat(t *testing.T) {
	pid := os.Getpid()
	cmd := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "lstart=")
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	start := "ps:" + strings.TrimSpace(string(out))
	if got := leaseProcessStartID(pid); got == nil || *got != start {
		t.Fatalf("process identity = %v, want %q", got, start)
	}
	if !ownerAlive(&leaseOwner{PID: uint32(pid), ProcessStartID: &start}) {
		t.Fatal("matching live owner was treated as stale")
	}
	stale := "ps:Thu Jan  1 00:00:00 1970"
	if ownerAlive(&leaseOwner{PID: uint32(pid), ProcessStartID: &stale}) {
		t.Fatal("reused live PID was treated as the original lease owner")
	}
}
