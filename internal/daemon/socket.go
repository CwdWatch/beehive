//go:build !windows

package daemon

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

const socketLockStaleAfter = 5 * time.Second

// CanConnectWorker reports whether a Unix-domain socket accepts a connection.
func CanConnectWorker(path string, timeout time.Duration) bool {
	c, err := net.DialTimeout("unix", path, timeout)
	if err == nil {
		_ = c.Close()
		return true
	}
	if op, ok := err.(*net.OpError); ok {
		if os.IsPermission(op.Err) {
			return true
		}
	}
	return false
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
		if err := os.Chmod(parent, 0700); err != nil {
			return err
		}
	} else if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("daemon socket path stat failed: %w", err)
	}
	if CanConnectWorker(path, 250*time.Millisecond) {
		return fmt.Errorf("daemon socket already in use: %s", path)
	}
	lock := path + ".lock"
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := os.Mkdir(lock, 0700)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return fmt.Errorf("daemon socket cleanup lock: %w", err)
		}
		if info, e := os.Stat(lock); e == nil && time.Since(info.ModTime()) > socketLockStaleAfter {
			_ = os.RemoveAll(lock)
			continue
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for daemon socket cleanup lock: %s", path)
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer os.RemoveAll(lock)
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
	deadline = time.Now().Add(time.Second)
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

// CleanupSocketPath removes only the exact socket inode owned by this instance.
func CleanupSocketPath(path string, expected os.FileInfo) {
	if expected == nil {
		return
	}
	lock := path + ".lock"
	if os.Mkdir(lock, 0700) != nil {
		return
	}
	defer os.RemoveAll(lock)
	st, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, expected) {
		return
	}
	_ = os.Remove(path)
}

// CleanupSocketPathAfterClose preserves live replacements and saturated listeners.
func CleanupSocketPathAfterClose(path string, expected os.FileInfo) {
	if expected == nil || !CanConnectWorker(path, 1*time.Millisecond) {
		CleanupSocketPath(path, expected)
	}
}

// RestrictSocketPath limits socket access to its owner.
func RestrictSocketPath(path string) { _ = os.Chmod(path, 0600) }
