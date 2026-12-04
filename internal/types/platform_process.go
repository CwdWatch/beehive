package types

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type SocketIdentity struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}

func SocketIdentityAt(path string) *SocketIdentity {
	fi, e := os.Lstat(path)
	if e != nil {
		return nil
	}
	if st, ok := fi.Sys().(interface {
		Dev() uint64
		Ino() uint64
	}); ok {
		return &SocketIdentity{st.Dev(), st.Ino()}
	}
	return nil
}
func ProcessStartID(pid uint32) *string {
	b, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if e != nil || pid == 0 {
		return nil
	}
	s := string(b)
	i := strings.LastIndex(s, ")")
	if i < 0 {
		return nil
	}
	v := strings.Fields(s[i+1:])
	if len(v) < 20 {
		return nil
	}
	x := "proc:" + v[19]
	return &x
}
func ProcessExecutablePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	p, e := os.Readlink(filepath.Clean(fmt.Sprintf("/proc/%d/exe", pid)))
	if e != nil {
		return ""
	}
	return p
}
func IsProcessAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	_, e := os.Stat(fmt.Sprintf("/proc/%d", pid))
	if e == nil {
		return true
	}
	_, e = os.FindProcess(int(pid))
	return e == nil
}
func ParseProcessID(s string) uint32 { n, _ := strconv.ParseUint(s, 10, 32); return uint32(n) }
