package daemon

import (
	"time"

	"golang.org/x/sys/unix"
)

func platformLeaseProcessStartID(pid int) *string {
	if pid <= 0 {
		return nil
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return nil
	}
	// Match ps lstart in UTC and the C locale, as persisted by Rust and Python.
	value := "ps:" + time.Unix(info.Proc.P_starttime.Sec, 0).UTC().Format(time.ANSIC)
	return &value
}
