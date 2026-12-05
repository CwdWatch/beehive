package types

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnixTransportBindConnectAndStaleDetection(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "daemon.sock")
	listener, e := BindTransport(path)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	if UnixListenerDefinitelyClosed(path) {
		t.Fatal("live listener reported closed")
	}
	accepted := make(chan error, 1)
	go func() {
		conn, e := listener.Accept()
		if e == nil {
			_ = conn.Close()
		}
		accepted <- e
	}()
	conn, e := ConnectTransport(context.Background(), path)
	if e != nil {
		t.Fatal(e)
	}
	_ = conn.Close()
	select {
	case e := <-accepted:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("accept did not complete")
	}
	if e := listener.Close(); e != nil {
		t.Fatal(e)
	}
	stalePath := filepath.Join(root, "stale.sock")
	stale, e := net.ListenUnix("unix", &net.UnixAddr{Name: stalePath, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	stale.SetUnlinkOnClose(false)
	if e = stale.Close(); e != nil {
		t.Fatal(e)
	}
	if !UnixListenerDefinitelyClosed(stalePath) {
		t.Fatal("refused stale socket not detected")
	}
}
func TestUnixTransportReanchorsLongSocketPaths(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, strings.Repeat("d", 90), strings.Repeat("e", 40))
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "s.sock")
	if len(path) <= 107 {
		t.Fatalf("test path too short: %d", len(path))
	}
	listener, e := BindTransport(path)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	if _, e := os.Lstat(path); e != nil {
		t.Fatalf("socket not at original path: %v", e)
	}
	conn, e := ConnectBlocking(path)
	if e != nil {
		t.Fatal(e)
	}
	_ = conn.Close()
}
