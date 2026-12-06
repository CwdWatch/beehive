package daemon

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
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

func TestDarwinLeaseDoesNotRetainZombieOwner(t *testing.T) {
	cmd := exec.Command("/bin/cat")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	owner := &leaseOwner{PID: uint32(pid), ProcessStartID: leaseProcessStartID(pid)}
	if owner.ProcessStartID == nil || !ownerAlive(owner) {
		t.Fatal("live child did not hold its lease")
	}
	kq, err := unix.Kqueue()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(kq)
	watch := unix.Kevent_t{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{watch}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	var events [1]unix.Kevent_t
	deadline := time.Now().Add(5 * time.Second)
	for {
		remaining := unix.NsecToTimespec(max(0, time.Until(deadline).Nanoseconds()))
		n, err := unix.Kevent(kq, nil, events[:], &remaining)
		if err == unix.EINTR && time.Now().Before(deadline) {
			continue
		}
		if err != nil || n != 1 || events[0].Fflags&unix.NOTE_EXIT == 0 {
			t.Fatalf("observe the unreaped child exit: events=%v, count=%d, error=%v", events, n, err)
		}
		break
	}
	if ownerAlive(owner) {
		t.Fatal("unreaped child retained its lease")
	}
}
