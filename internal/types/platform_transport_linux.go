//go:build linux

package types

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

const maxUnixSocketPath = 107

func resolveUnixSocketAddress(path string) (UnixSocketAddress, error) {
	if len(path) <= maxUnixSocketPath {
		return UnixSocketAddress{Path: path}, nil
	}
	abs, e := filepath.Abs(path)
	if e != nil {
		return UnixSocketAddress{}, e
	}
	name := filepath.Base(abs)
	parent := filepath.Dir(abs)
	fd, e := syscall.Open(parent, 0x200000|syscall.O_CLOEXEC, 0)
	if e != nil {
		return UnixSocketAddress{}, fmt.Errorf("open socket directory %s: %w", parent, e)
	}
	dir := os.NewFile(uintptr(fd), parent)
	effective := fmt.Sprintf("/proc/self/fd/%d/%s", fd, name)
	if len(effective) > maxUnixSocketPath {
		_ = dir.Close()
		return UnixSocketAddress{}, fmt.Errorf("AF_UNIX socket path exceeds the %d-byte limit: %s", maxUnixSocketPath, path)
	}
	return UnixSocketAddress{Path: effective, dir: dir}, nil
}
func ensureSameUserPeer(conn net.Conn, path string) error {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return fmt.Errorf("socket peer credentials unavailable for %s", path)
	}
	raw, e := sc.SyscallConn()
	if e != nil {
		return e
	}
	var peer uint32
	var credErr error
	e = raw.Control(func(fd uintptr) {
		cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if err != nil {
			credErr = err
			return
		}
		peer = cred.Uid
	})
	if e != nil {
		return e
	}
	if credErr != nil {
		return credErr
	}
	uid := uint32(os.Geteuid())
	if peer != uid {
		return fmt.Errorf("Socket %s is served by uid %d, not the current user (uid %d)", path, peer, uid)
	}
	return nil
}
func unixListenerDefinitelyClosed(path string) bool {
	a, e := resolveUnixSocketAddress(filepath.Clean(path))
	if e != nil {
		return false
	}
	defer a.Close()
	fd, e := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_NONBLOCK, 0)
	if e != nil {
		return false
	}
	defer syscall.Close(fd)
	e = syscall.Connect(fd, &syscall.SockaddrUnix{Name: a.Path})
	return e == syscall.ECONNREFUSED
}
