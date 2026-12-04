package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const minStaleLockAge = 2 * time.Second

type LockDir struct {
	path    string
	created time.Time
}

func LockPathFor(file string) string { return file + ".lock" }
func AcquireLockDir(file string, staleAfter time.Duration) (*LockDir, error) {
	p := LockPathFor(file)
	if staleAfter < minStaleLockAge {
		staleAfter = minStaleLockAge
	}
	for attempt := 0; attempt < 2; attempt++ {
		err := os.Mkdir(p, 0700)
		if err == nil {
			st, e := os.Stat(p)
			if e != nil {
				_ = os.Remove(p)
				return nil, e
			}
			return &LockDir{p, st.ModTime()}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		st, e := os.Stat(p)
		if e != nil {
			if errors.Is(e, os.ErrNotExist) {
				continue
			}
			return nil, e
		}
		if time.Since(st.ModTime()) < staleAfter {
			return nil, fmt.Errorf("lock held: %s: %w", p, os.ErrExist)
		}
		if e = os.RemoveAll(p); e != nil {
			return nil, e
		}
	}
	return nil, fmt.Errorf("lock contention: %s: %w", p, os.ErrExist)
}
func (l *LockDir) Path() string { return l.path }
func (l *LockDir) Close() error {
	if l == nil {
		return nil
	}
	st, e := os.Stat(l.path)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	if !st.ModTime().Equal(l.created) {
		return nil
	}
	return os.Remove(l.path)
}
func (l *LockDir) Release() error       { return l.Close() }
func LockExclusive(file *os.File) error { return syscall.Flock(int(file.Fd()), syscall.LOCK_EX) }
func TryLockExclusive(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
func UnlockFile(file *os.File) error     { return syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }
func EnsureLockParent(path string) error { return os.MkdirAll(filepath.Dir(path), 0700) }
