package types

import (
	"context"
	"net"
	"os"
	"path/filepath"
)

type UnixSocketAddress struct {
	Path string
	dir  *os.File
}

func NewUnixSocketAddress(path string) UnixSocketAddress { return UnixSocketAddress{Path: path} }
func (a *UnixSocketAddress) Close() error {
	if a.dir == nil {
		return nil
	}
	e := a.dir.Close()
	a.dir = nil
	return e
}
func UnixListenerDefinitelyClosed(path string) bool { return unixListenerDefinitelyClosed(path) }

type unixTransportListener struct {
	listener *net.UnixListener
	address  UnixSocketAddress
}

func (l *unixTransportListener) Accept() (net.Conn, error) { return l.listener.Accept() }
func (l *unixTransportListener) Close() error {
	e := l.listener.Close()
	_ = l.address.Close()
	return e
}
func (l *unixTransportListener) Addr() net.Addr { return l.listener.Addr() }
func BindTransport(path string) (net.Listener, error) {
	a, e := resolveUnixSocketAddress(filepath.Clean(path))
	if e != nil {
		return nil, e
	}
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: a.Path, Net: "unix"})
	if e != nil {
		_ = a.Close()
		return nil, e
	}
	l.SetUnlinkOnClose(true)
	return &unixTransportListener{listener: l, address: a}, nil
}
func ConnectTransport(ctx context.Context, path string) (net.Conn, error) {
	a, e := resolveUnixSocketAddress(filepath.Clean(path))
	if e != nil {
		return nil, e
	}
	defer a.Close()
	c, e := (&net.Dialer{}).DialContext(ctx, "unix", a.Path)
	if e != nil {
		return nil, e
	}
	if e = ensureSameUserPeer(c, path); e != nil {
		_ = c.Close()
		return nil, e
	}
	return c, nil
}
func ConnectBlocking(path string) (net.Conn, error) {
	a, e := resolveUnixSocketAddress(filepath.Clean(path))
	if e != nil {
		return nil, e
	}
	defer a.Close()
	c, e := net.Dial("unix", a.Path)
	if e != nil {
		return nil, e
	}
	if e = ensureSameUserPeer(c, path); e != nil {
		_ = c.Close()
		return nil, e
	}
	return c, nil
}
