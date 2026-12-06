package types

import (
	"time"

	"golang.org/x/sys/unix"
)

func platformProcessStartID(pid uint32) *string {
	if pid == 0 || pid > 1<<31-1 {
		return nil
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", int(pid))
	if err != nil {
		return nil
	}
	// Match ps lstart in UTC and the C locale, as persisted by Rust and Python.
	value := "ps:" + time.Unix(info.Proc.P_starttime.Sec, 0).UTC().Format(time.ANSIC)
	return &value
}
