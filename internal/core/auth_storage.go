package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type AuthStorageBackend interface {
	Read() (*string, error)
	WithLock(func(*string) (*string, error)) error
}
type InMemoryAuthStorageBackend struct {
	mu    sync.Mutex
	value *string
}

func (b *InMemoryAuthStorageBackend) Read() (*string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.value == nil {
		return nil, nil
	}
	v := *b.value
	return &v, nil
}
func (b *InMemoryAuthStorageBackend) WithLock(fn func(*string) (*string, error)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var current *string
	if b.value != nil {
		v := *b.value
		current = &v
	}
	next, e := fn(current)
	if e == nil && next != nil {
		v := *next
		b.value = &v
	}
	return e
}

type FileAuthStorageBackend struct {
	AuthPath string
	mu       sync.Mutex
}

func NewFileAuthStorageBackend(path string) *FileAuthStorageBackend {
	return &FileAuthStorageBackend{AuthPath: path}
}
func (b *FileAuthStorageBackend) Read() (*string, error) {
	var out *string
	e := b.WithLock(func(v *string) (*string, error) { out = v; return nil, nil })
	return out, e
}
func (b *FileAuthStorageBackend) WithLock(fn func(*string) (*string, error)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	dir := filepath.Dir(b.AuthPath)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	var lock *LockDir
	var lockErr error
	for attempt := 0; attempt < 10; attempt++ {
		lock, lockErr = AcquireLockDir(b.AuthPath, 10*time.Second)
		if lockErr == nil {
			break
		}
		if !errors.Is(lockErr, os.ErrExist) {
			return lockErr
		}
		if attempt < 9 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if lockErr != nil {
		return fmt.Errorf("failed to acquire auth storage lock: %w", lockErr)
	}
	defer lock.Close()
	if _, e := os.Stat(b.AuthPath); errors.Is(e, os.ErrNotExist) {
		f, e := os.OpenFile(b.AuthPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil && !errors.Is(e, os.ErrExist) {
			return e
		}
		if e == nil {
			if _, e = f.Write([]byte("{}")); e != nil {
				f.Close()
				return e
			}
			if e = f.Close(); e != nil {
				return e
			}
		}
	} else if e != nil {
		return e
	}
	data, e := os.ReadFile(b.AuthPath)
	if e != nil {
		return e
	}
	cur := string(data)
	next, e := fn(&cur)
	if e != nil || next == nil {
		return e
	}
	tmp, e := os.CreateTemp(dir, ".auth-*")
	if e != nil {
		return e
	}
	name := tmp.Name()
	defer os.Remove(name)
	if e = tmp.Chmod(0600); e == nil {
		_, e = tmp.WriteString(*next)
	}
	if e == nil {
		e = tmp.Sync()
	}
	ce := tmp.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(name, b.AuthPath); e != nil {
		return e
	}
	directory, e := os.Open(dir)
	if e != nil {
		return e
	}
	e = directory.Sync()
	closeErr := directory.Close()
	if e != nil {
		return e
	}
	return closeErr
}
func ParseStorageData(content *string) (AuthStorageData, error) {
	out := AuthStorageData{}
	if content == nil || *content == "" {
		return out, nil
	}
	if e := json.Unmarshal([]byte(*content), &out); e != nil {
		return AuthStorageData{}, e
	}
	if out.Values == nil {
		return AuthStorageData{}, fmt.Errorf("invalid auth storage: expected a JSON object")
	}
	return out, nil
}
