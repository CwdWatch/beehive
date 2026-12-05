//go:build !linux && !darwin

package types

import (
	"errors"
	"fmt"
	"net"
)

func resolveUnixSocketAddress(path string) (UnixSocketAddress, error) {
	if len(path) > 107 {
		return UnixSocketAddress{}, fmt.Errorf("AF_UNIX socket path exceeds the 107-byte limit: %s", path)
	}
	return UnixSocketAddress{Path: path}, nil
}
func ensureSameUserPeer(net.Conn, string) error {
	return errors.New("peer credential verification is unavailable on this platform")
}
func unixListenerDefinitelyClosed(string) bool { return false }
