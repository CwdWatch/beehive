package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const bootstrapLockName = ".bootstrap-lock"
const bootstrapLockRetryMS = 100
const bootstrapLockStaleWithoutPIDMS = 30_000
const bootstrapLockWait = 120 * time.Second

type DirLockAttempt int

const (
	DirLockAcquired DirLockAttempt = iota
	DirLockHeld
	DirLockReclaimed
)

func strictPID(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, e := strconv.Atoi(s)
	return n, e == nil && n > 0
}
func processAlive(pid int) bool {
	e := syscall.Kill(pid, 0)
	return e == nil || errors.Is(e, syscall.EPERM)
}
func tryAcquireDirLock(path string) (DirLockAttempt, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return DirLockHeld, err
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	token := fmt.Sprintf("%d-%s", os.Getpid(), hex.EncodeToString(nonce[:]))
	temp := path + ".candidate-" + token
	f, e := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if e != nil {
		return DirLockHeld, e
	}
	_, we := fmt.Fprintln(f, os.Getpid())
	ce := f.Close()
	if we != nil {
		os.Remove(temp)
		return DirLockHeld, we
	}
	if ce != nil {
		os.Remove(temp)
		return DirLockHeld, ce
	}
	if e = os.Link(temp, path); e == nil {
		_ = os.Remove(temp)
		return DirLockAcquired, nil
	}
	raw, re := os.ReadFile(path)
	var pid int
	var valid bool
	if re != nil {
		if errors.Is(re, os.ErrNotExist) {
			_ = os.Remove(temp)
			return DirLockReclaimed, nil
		}
		if st, se := os.Stat(path); se == nil && st.IsDir() {
			raw, re = os.ReadFile(filepath.Join(path, "pid"))
		}
		if re == nil {
			pid, valid = strictPID(string(raw))
		}
	}
	stale := false
	if valid {
		stale = !processAlive(pid)
	} else if st, se := os.Stat(path); se == nil {
		stale = time.Since(st.ModTime()) > time.Duration(bootstrapLockStaleWithoutPIDMS)*time.Millisecond
	}
	result := DirLockHeld
	if stale {
		aside := path + ".stale-" + token
		if e = os.Rename(path, aside); e == nil {
			if e = os.Remove(aside); e == nil {
				result = DirLockReclaimed
			}
		} else if errors.Is(e, os.ErrNotExist) {
			result = DirLockReclaimed
		}
	}
	_ = os.Remove(temp)
	return result, nil
}

type BootstrapLock struct{ path string }

func (g *BootstrapLock) Close() error { return os.Remove(g.path) }
func AcquireBootstrapLock(venv string) (*BootstrapLock, error) {
	path := filepath.Join(filepath.Dir(venv), filepath.Base(venv)+bootstrapLockName)
	deadline := time.Now().Add(bootstrapLockWait)
	for {
		a, e := tryAcquireDirLock(path)
		if e != nil {
			return nil, e
		}
		if a == DirLockAcquired {
			return &BootstrapLock{path}, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out after %d seconds waiting for the Python kernel bootstrap lock at %s", int(bootstrapLockWait.Seconds()), path)
		}
		time.Sleep(bootstrapLockRetryMS * time.Millisecond)
	}
}
func LockCreationDenied(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EROFS)
}
