package core

import (
	"encoding/json"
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
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

type AuthStorageBackend interface {
	Read() (*string, error)
	WithLock(func(*string) (*string, error)) error
	RefreshLock(provider string) (*RefreshLock, error)
}
type InMemoryAuthStorageBackend struct {
	mu    sync.Mutex
	value *string
}

func (b *InMemoryAuthStorageBackend) RefreshLock(string) (*RefreshLock, error) { return nil, nil }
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
}

var authProcessLocks sync.Map

func authProcessLock(path string) *sync.Mutex {
	lock, _ := authProcessLocks.LoadOrStore(path, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

func NewFileAuthStorageBackend(path string) *FileAuthStorageBackend {
	return &FileAuthStorageBackend{AuthPath: path}
}

type cachedAuthRead struct {
	info    os.FileInfo
	content string
}

var authReadCache = struct {
	sync.Mutex
	entries map[string]cachedAuthRead
}{entries: map[string]cachedAuthRead{}}

func cachedAuthDocument(path string) *string {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	authReadCache.Lock()
	defer authReadCache.Unlock()
	cached, ok := authReadCache.entries[path]
	if !ok || !os.SameFile(cached.info, info) || cached.info.Size() != info.Size() || !cached.info.ModTime().Equal(info.ModTime()) {
		return nil
	}
	content := cached.content
	return &content
}

func (b *FileAuthStorageBackend) Read() (*string, error) {
	if cached := cachedAuthDocument(b.AuthPath); cached != nil {
		return cached, nil
	}
	var content *string
	var identity os.FileInfo
	err := b.withFileLock(func(_ string, current *string) (*string, error) {
		content = current
		if current != nil {
			identity, _ = os.Stat(b.AuthPath)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	if content != nil && identity != nil {
		authReadCache.Lock()
		authReadCache.entries[b.AuthPath] = cachedAuthRead{info: identity, content: *content}
		authReadCache.Unlock()
	}
	return content, nil
}
func (b *FileAuthStorageBackend) WithLock(fn func(*string) (*string, error)) error {
	return b.withFileLock(func(_ string, current *string) (*string, error) { return fn(current) })
}
func (b *FileAuthStorageBackend) withFileLock(fn func(string, *string) (*string, error)) error {
	processLock := authProcessLock(b.AuthPath)
	processLock.Lock()
	defer processLock.Unlock()
	dir := filepath.Dir(b.AuthPath)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err = os.Chmod(dir, 0700); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if _, err := os.Stat(b.AuthPath); errors.Is(err, os.ErrNotExist) {
		f, openErr := os.OpenFile(b.AuthPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if openErr != nil && !errors.Is(openErr, os.ErrExist) {
			return openErr
		}
		if openErr == nil {
			_, _ = f.Write([]byte("{}"))
			_ = f.Close()
		}
	} else if err != nil {
		return err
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
	var current *string
	if _, err := os.Stat(b.AuthPath); err == nil {
		data, readErr := os.ReadFile(b.AuthPath)
		if readErr != nil {
			return readErr
		}
		if !utf8.Valid(data) {
			return fmt.Errorf("auth storage contains invalid UTF-8")
		}
		value := string(data)
		current = &value
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next, err := fn(dir, current)
	if err != nil || next == nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".auth-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.WriteString(*next)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, b.AuthPath)
}

// RefreshLock is a process-released exclusive lock for one provider's OAuth refresh.
// The persistent lock file is deliberately never removed: unlinking it could let
// waiters lock different inodes and break cross-process exclusion.
type RefreshLock struct{ file *os.File }

func (l *RefreshLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	e := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	ce := l.file.Close()
	if e != nil {
		return e
	}
	return ce
}

func (b *FileAuthStorageBackend) RefreshLock(provider string) (*RefreshLock, error) {
	var hash uint64 = 0xcbf29ce484222325
	for _, c := range []byte(provider) {
		hash ^= uint64(c)
		hash *= 0x100000001b3
	}
	path := fmt.Sprintf("%s.refresh.%016x.lock", b.AuthPath, hash)
	file, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	for attempt := 0; attempt < 150; attempt++ {
		e = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if e == nil {
			return &RefreshLock{file: file}, nil
		}
		if !errors.Is(e, syscall.EWOULDBLOCK) && !errors.Is(e, syscall.EAGAIN) {
			_ = file.Close()
			return nil, e
		}
		if attempt < 149 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	_ = file.Close()
	return nil, fmt.Errorf("failed to acquire the %s refresh lock: locked by a live holder", provider)
}

func ParseStorageData(content *string) (AuthStorageData, error) {
	out := AuthStorageData{}
	if content == nil || *content == "" {
		return out, nil
	}
	// encoding/json replaces invalid UTF-8 and unpaired surrogates with U+FFFD,
	// whereas serde_json rejects them instead of changing persisted data.
	if !utf8.ValidString(*content) {
		return out, fmt.Errorf("auth storage contains invalid UTF-8")
	}
	inString := false
	for i := 0; i < len(*content); i++ {
		switch (*content)[i] {
		case '"':
			inString = !inString
		case '\\':
			if !inString || i+1 >= len(*content) {
				continue
			}
			i++
			if (*content)[i] != 'u' || i+4 >= len(*content) {
				continue
			}
			value, err := strconv.ParseUint((*content)[i+1:i+5], 16, 16)
			if err != nil {
				continue // json.Unmarshal reports malformed escapes.
			}
			i += 4
			if value >= 0xd800 && value <= 0xdbff {
				if i+6 >= len(*content) || (*content)[i+1:i+3] != `\u` {
					return out, fmt.Errorf("auth storage contains unpaired Unicode surrogate")
				}
				low, err := strconv.ParseUint((*content)[i+3:i+7], 16, 16)
				if err != nil || low < 0xdc00 || low > 0xdfff {
					return out, fmt.Errorf("auth storage contains unpaired Unicode surrogate")
				}
				i += 6
			} else if value >= 0xdc00 && value <= 0xdfff {
				return out, fmt.Errorf("auth storage contains unpaired Unicode surrogate")
			}
		}
	}
	if e := json.Unmarshal([]byte(*content), &out); e != nil {
		return AuthStorageData{}, e
	}
	if out.Values == nil {
		return AuthStorageData{}, fmt.Errorf("invalid auth storage: expected a JSON object")
	}
	// Validate every number before duplicate keys discard earlier values.
	decoder := json.NewDecoder(strings.NewReader(*content))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return AuthStorageData{}, err
		}
		if number, ok := token.(json.Number); ok {
			if _, _, _, err := parseAuthNumber(string(number)); err != nil {
				return AuthStorageData{}, err
			}
		}
	}
	for _, key := range out.Keys() {
		value, err := normalizeSerdeJSONValue(out.Values[key])
		if err != nil {
			return AuthStorageData{}, err
		}
		out.Values[key] = value
	}
	return out, nil
}

// serde_json parses nested objects too, retaining the first key position and
// replacing its value when a key occurs again.
func normalizeSerdeJSONValue(raw json.RawMessage) (json.RawMessage, error) {
	switch raw[0] {
	case '{':
		var object types.OrderedObject
		if err := json.Unmarshal(raw, &object); err != nil {
			return nil, err
		}
		for _, key := range object.Keys {
			value, err := normalizeSerdeJSONValue(object.Values[key])
			if err != nil {
				return nil, err
			}
			object.Values[key] = value
		}
		return json.Marshal(object)
	case '[':
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		for i, value := range values {
			var err error
			values[i], err = normalizeSerdeJSONValue(value)
			if err != nil {
				return nil, err
			}
		}
		return json.Marshal(values)
	case '"':
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return json.Marshal(value)
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		kind, integer, value, err := parseAuthNumber(string(raw))
		if err != nil {
			return nil, err
		}
		if kind == 'f' {
			return json.RawMessage(formatAuthFloat(value)), nil
		}
		if kind == 'i' {
			return json.RawMessage("-" + strconv.FormatUint(integer, 10)), nil
		}
		return json.RawMessage(strconv.FormatUint(integer, 10)), nil
	default:
		return raw, nil
	}
}
