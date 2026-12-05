package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	minStaleLockAge   = 2 * time.Second
	maxLockOwnerBytes = 256
)

type LockDir struct {
	path    string
	owner   string
	created time.Time
}

func LockPathFor(file string) string { return file + ".lock" }

func AcquireLockDir(file string, staleAfter time.Duration) (*LockDir, error) {
	return acquireLockDir(file, staleAfter, "")
}

func AcquireLockDirRetrying(file string, staleAfter time.Duration, attempts int, interval time.Duration) (*LockDir, error) {
	if attempts < 1 {
		attempts = 1
	}
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		var lock *LockDir
		lock, err = AcquireLockDir(file, staleAfter)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, err
		}
		if attempt+1 < attempts {
			time.Sleep(interval)
		}
	}
	return nil, err
}

func AcquireOwnedLockDir(file string, staleAfter time.Duration, attempts int, interval time.Duration) (*LockDir, error) {
	if attempts < 1 {
		attempts = 1
	}
	var err error
	owner := lockOwnerIdentity()
	for attempt := 0; attempt < attempts; attempt++ {
		var lock *LockDir
		lock, err = acquireLockDir(file, staleAfter, owner)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, err
		}
		if attempt+1 < attempts {
			time.Sleep(interval)
		}
	}
	return nil, err
}

func acquireLockDir(file string, staleAfter time.Duration, owner string) (*LockDir, error) {
	path := LockPathFor(file)
	if staleAfter < minStaleLockAge {
		staleAfter = minStaleLockAge
	}
	created, err := createLockDir(path, owner)
	if err == nil {
		return &LockDir{path: path, owner: owner, created: created}, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err = judgeAndReclaimLock(path, staleAfter); err != nil {
		return nil, err
	}
	created, err = createLockDir(path, owner)
	if errors.Is(err, os.ErrExist) {
		return nil, lockHeld(path)
	}
	if err != nil {
		return nil, err
	}
	return &LockDir{path: path, owner: owner, created: created}, nil
}

func lockHeld(path string) error {
	return fmt.Errorf("Lock file is already being held: %s: %w", path, errors.Join(os.ErrExist, syscall.EWOULDBLOCK))
}

func probeLockMtime() time.Time {
	now := time.Now().UnixMilli()
	seconds := (now + 999) / 1000
	return time.Unix(seconds, int64(5*time.Millisecond))
}

func createLockDir(path, owner string) (time.Time, error) {
	if err := os.Mkdir(path, 0777); err != nil {
		return time.Time{}, err
	}
	cleanup := func(err error) (time.Time, error) {
		_ = os.Remove(filepath.Join(path, "owner"))
		_ = os.Remove(path)
		return time.Time{}, err
	}
	if owner != "" {
		if err := os.Chmod(path, 0700); err != nil {
			return cleanup(err)
		}
		if err := os.WriteFile(filepath.Join(path, "owner"), []byte(owner+"\n"), 0600); err != nil {
			return cleanup(err)
		}
	}
	stamp := probeLockMtime()
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		return cleanup(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return cleanup(err)
	}
	return info.ModTime(), nil
}

func judgeAndReclaimLock(path string, staleAfter time.Duration) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		if legacyLockFileHeld(path) {
			return lockHeld(path)
		}
		if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
			return nil
		} else {
			return err
		}
	}
	if info.IsDir() && time.Since(info.ModTime()) > staleAfter {
		if owner, ok := readLockOwner(path); ok && !lockOwnerDead(owner) {
			return lockHeld(path)
		}
		return reclaimLockDir(path, info.ModTime())
	}
	return lockHeld(path)
}

func reclaimLockDir(path string, observed time.Time) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.ModTime().Equal(observed) {
		return lockHeld(path)
	}
	if err := os.Remove(filepath.Join(path, "owner")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else {
		return err
	}
}

func legacyLockFileHeld(path string) bool {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true
	}
	if err == nil {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	}
	return false
}

func readLockOwner(path string) (string, bool) {
	file, err := os.Open(filepath.Join(path, "owner"))
	if err != nil {
		return "", false
	}
	defer file.Close()
	contents, err := io.ReadAll(io.LimitReader(file, maxLockOwnerBytes+1))
	if err != nil || len(contents) > maxLockOwnerBytes {
		return "", false
	}
	return string(contents), true
}

func lockOwnerDead(record string) bool {
	pidText, token, ok := strings.Cut(strings.TrimSpace(record), " ")
	pid, err := strconv.ParseUint(pidText, 10, 32)
	if !ok || token == "" || err != nil || pid == 0 || pid > uint64(^uint32(0)>>1) {
		return true
	}
	err = syscall.Kill(int(pid), 0)
	return errors.Is(err, syscall.ESRCH)
}

var lockOwnerTokenOnce sync.Once
var lockOwnerToken string

func lockOwnerIdentity() string {
	lockOwnerTokenOnce.Do(func() {
		var token [16]byte
		if _, err := rand.Read(token[:]); err == nil {
			lockOwnerToken = hex.EncodeToString(token[:])
		}
	})
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return fmt.Sprintf("%d %s.%d", os.Getpid(), lockOwnerToken, time.Now().UnixNano())
	}
	return fmt.Sprintf("%d %s.%s", os.Getpid(), lockOwnerToken, hex.EncodeToString(nonce[:]))
}

func (l *LockDir) Path() string { return l.path }

func (l *LockDir) EnsureOwned() error {
	if l == nil {
		return errors.New("nil lock")
	}
	if l.owner != "" {
		owner, ok := readLockOwner(l.path)
		if !ok || strings.TrimSpace(owner) != l.owner {
			return fmt.Errorf("harness state lock lost: %s", l.path)
		}
	}
	return nil
}

func (l *LockDir) Close() error {
	if l == nil {
		return nil
	}
	info, err := os.Lstat(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.ModTime().Equal(l.created) {
		return nil
	}
	if l.owner != "" {
		if err := l.EnsureOwned(); err != nil {
			return nil
		}
		if err := os.Remove(filepath.Join(l.path, "owner")); err != nil {
			return err
		}
	}
	if err := os.Remove(l.path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else {
		return err
	}
}
func (l *LockDir) Release() error       { return l.Close() }
func LockExclusive(file *os.File) error { return syscall.Flock(int(file.Fd()), syscall.LOCK_EX) }
func TryLockExclusive(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
func UnlockFile(file *os.File) error     { return syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }
func EnsureLockParent(path string) error { return os.MkdirAll(filepath.Dir(path), 0700) }
