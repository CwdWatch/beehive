package types

import (
	"net"
	"os"
	"path/filepath"
)

type UnixSocketAddress struct{ Path string }

func NewUnixSocketAddress(path string) UnixSocketAddress { return UnixSocketAddress{Path: path} }
func UnixListenerDefinitelyClosed(path string) bool {
	c, e := net.Dial("unix", path)
	if e == nil {
		_ = c.Close()
		return false
	}
	_, e = os.Lstat(path)
	return e != nil
}
func ConnectBlocking(path string) (net.Conn, error) { return net.Dial("unix", filepath.Clean(path)) }
