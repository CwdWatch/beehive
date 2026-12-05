//go:build !windows

package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const socketLockStaleAfter = 5 * time.Second

// CanConnectWorker reports whether a Unix-domain socket accepts a connection.
func CanConnectWorker(path string, timeout time.Duration) bool {
	c, err := connectSocketWithin(path, timeout)
	if err == nil {
		_ = c.Close()
		return true
	}
	return errors.Is(err, os.ErrPermission)
}

func connectSocketWithin(path string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return types.ConnectTransport(ctx, path)
}

// PrepareSocketPath creates a private parent and removes a stale Unix socket.
func PrepareSocketPath(path string) error {
	parent := filepath.Dir(path)
	if parent == SocketDir() || !dirExists(parent) {
		if err := os.MkdirAll(parent, 0700); err != nil {
			return err
		}
		st, err := os.Lstat(parent)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return fmt.Errorf("daemon socket directory is a symlink or not a directory: %s", parent)
		}
		if stat, ok := st.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Getuid() {
			return fmt.Errorf("daemon socket directory %s is owned by uid %d, not the current user (uid %d); remove it or set TMPDIR", parent, stat.Uid, os.Getuid())
		}
		if err := os.Chmod(parent, 0700); err != nil {
			return err
		}
	} else if err := EnsureDir(parent); err != nil {
		return err
	}
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("daemon socket path stat failed: %w", err)
	}
	if CanConnectWorker(path, 250*time.Millisecond) {
		return fmt.Errorf("daemon socket already in use: %s", path)
	}
	unlock, err := acquireSocketCleanupLock(path, 15*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("daemon socket path exists and is not a socket: %s", path)
	}
	if CanConnectWorker(path, 250*time.Millisecond) {
		return fmt.Errorf("daemon socket already in use: %s", path)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
		now, e := os.Lstat(path)
		if os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		if !os.SameFile(current, now) {
			return fmt.Errorf("daemon socket changed ownership while waiting for cleanup: %s", path)
		}
		if CanConnectWorker(path, 250*time.Millisecond) {
			return fmt.Errorf("daemon socket already in use: %s", path)
		}
	}
	if CanConnectWorker(path, 250*time.Millisecond) {
		return fmt.Errorf("daemon socket already in use: %s", path)
	}
	now, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(current, now) {
		return fmt.Errorf("daemon socket changed ownership while waiting for cleanup: %s", path)
	}
	return os.Remove(path)
}

func dirExists(path string) bool { st, err := os.Lstat(path); return err == nil && st.IsDir() }

func acquireSocketCleanupLock(path string, wait time.Duration) (func(), error) {
	lock := path + ".lock"
	deadline := time.Now().Add(wait)
	for {
		err := os.Mkdir(lock, 0700)
		if err == nil {
			return func() { _ = os.RemoveAll(lock) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("daemon socket cleanup lock: %w", err)
		}
		if info, statErr := os.Stat(lock); statErr == nil && time.Since(info.ModTime()) > socketLockStaleAfter {
			_ = os.RemoveAll(lock)
			continue
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("timed out waiting for daemon socket cleanup lock: %s", path)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// CleanupSocketPath removes the path under the cleanup lock, respecting an optional identity gate.
func CleanupSocketPath(path string, expected os.FileInfo) {
	if _, err := os.Lstat(path); err != nil {
		return
	}
	unlock, err := acquireSocketCleanupLock(path, 0)
	if err != nil {
		return
	}
	defer unlock()
	if expected != nil {
		st, statErr := os.Lstat(path)
		if statErr != nil || !os.SameFile(st, expected) {
			return
		}
	}
	_ = os.Remove(path)
}

// CleanupSocketPathAfterClose preserves live replacements and ambiguous probes.
func CleanupSocketPathAfterClose(path string, expected os.FileInfo) {
	if expected == nil || runtime.GOOS != "linux" {
		return
	}
	if _, err := os.Lstat(path); err != nil || !unixListenerDefinitelyClosed(path) {
		return
	}
	CleanupSocketPath(path, expected)
}

func unixListenerDefinitelyClosed(path string) bool {
	return types.UnixListenerDefinitelyClosed(path)
}

// RestrictSocketPath limits socket access to its owner.
func RestrictSocketPath(path string) { _ = os.Chmod(path, 0600) }
