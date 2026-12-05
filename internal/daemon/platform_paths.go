package daemon

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

type SocketIdentity struct {
	UID  uint32
	GID  uint32
	Mode uint32
}

func socketDirFor(tmp string, uid uint32) string {
	name := fmt.Sprintf("beehive-%d", uid)
	dir := filepath.Join(tmp, name)
	if runtime.GOOS != "linux" && len(filepath.Join(dir, "worker-000000000000-000000000000.sock")) >= 104 {
		return filepath.Join("/tmp", name)
	}
	return dir
}
func SocketDir() string {
	tmp := os.Getenv("TMPDIR")
	if tmp == "" {
		tmp = "/tmp"
	}
	return socketDirFor(tmp, uint32(os.Getuid()))
}
func DefaultDaemonSocketPath() string { return filepath.Join(SocketDir(), "daemon.sock") }
func WorkerSocketPath(supervisorSocketPath, workerID string) string {
	h := sha256.Sum256([]byte(supervisorSocketPath))
	key := fmt.Sprintf("%x", h)[:12]
	if len(workerID) > 12 {
		workerID = workerID[:12]
	}
	return filepath.Join(SocketDir(), fmt.Sprintf("worker-%s-%s.sock", key, workerID))
}
