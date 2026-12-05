//go:build darwin

package types

import (
	"fmt"
	"net"
	"os"
	"syscall"
	"unsafe"
)

const maxUnixSocketPath = 103

func resolveUnixSocketAddress(path string) (UnixSocketAddress, error) {
	if len(path) > maxUnixSocketPath {
		return UnixSocketAddress{}, fmt.Errorf("AF_UNIX socket path exceeds the %d-byte limit: %s", maxUnixSocketPath, path)
	}
	return UnixSocketAddress{Path: path}, nil
}

// xucred is the LOCAL_PEERCRED payload returned by Darwin getsockopt.
type darwinXUcred struct {
	version uint32
	uid     uint32
	groups  int16
	_       [2]byte
	_       [16]uint32
}

func ensureSameUserPeer(conn net.Conn, path string) error {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return fmt.Errorf("socket peer credentials unavailable for %s", path)
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return err
	}
	var peer uint32
	var credentialErr error
	err = raw.Control(func(fd uintptr) {
		var credential darwinXUcred
		length := uint32(unsafe.Sizeof(credential))
		_, _, errno := syscall.Syscall6(
			syscall.SYS_GETSOCKOPT,
			fd,
			0, // SOL_LOCAL
			1, // LOCAL_PEERCRED
			uintptr(unsafe.Pointer(&credential)),
			uintptr(unsafe.Pointer(&length)),
			0,
		)
		if errno != 0 {
			credentialErr = errno
			return
		}
		if length < uint32(unsafe.Offsetof(darwinXUcred{}.groups)) || credential.version != 0 || credential.groups < 0 || credential.groups > 16 {
			credentialErr = fmt.Errorf("invalid LOCAL_PEERCRED response")
			return
		}
		peer = credential.uid
	})
	if err != nil {
		return err
	}
	if credentialErr != nil {
		return credentialErr
	}
	uid := uint32(os.Geteuid())
	if peer != uid {
		return fmt.Errorf("Socket %s is served by uid %d, not the current user (uid %d)", path, peer, uid)
	}
	return nil
}

func unixListenerDefinitelyClosed(string) bool { return false }
