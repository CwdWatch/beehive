package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const ConfigDirName = ".beehive"
const maxProjectSettingsBytes = 4 << 20

type SettingsScope uint8

const (
	SettingsScopeGlobal SettingsScope = iota
	SettingsScopeProject
)

type SettingsStorage interface {
	Read(SettingsScope) (*string, error)
	WithLock(SettingsScope, func(*string) *string) error
}
type FileSettingsStorage struct {
	GlobalPath, ProjectPath, ProjectRoot string
	mu                                   sync.Mutex
}

func NewFileSettingsStorage(cwd, agentDir string) *FileSettingsStorage {
	return &FileSettingsStorage{GlobalPath: filepath.Join(agentDir, "settings.json"), ProjectRoot: cwd, ProjectPath: filepath.Join(cwd, ConfigDirName, "settings.json")}
}
func (s *FileSettingsStorage) path(scope SettingsScope) (string, error) {
	if scope != SettingsScopeProject {
		return s.GlobalPath, nil
	}
	root, err := resolveWithMissing(s.ProjectRoot)
	if err != nil {
		return "", err
	}
	target, err := resolveWithMissing(s.ProjectPath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("Project settings path %s resolves outside the project root %s", s.ProjectPath, s.ProjectRoot)
	}
	return target, nil
}
func (s *FileSettingsStorage) Read(scope SettingsScope) (*string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, e := s.path(scope)
	if e != nil {
		return nil, e
	}
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if scope == SettingsScopeProject && len(b) > maxProjectSettingsBytes {
		return nil, fmt.Errorf("Project settings file exceeds %d bytes", maxProjectSettingsBytes)
	}
	v := string(b)
	return &v, nil
}
func (s *FileSettingsStorage) WithLock(scope SettingsScope, update func(*string) *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, e := s.path(scope)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	unlock, e := acquireSettingsLock(path)
	if e != nil {
		return e
	}
	defer unlock()
	cur, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		e = nil
	}
	if e != nil {
		return e
	}
	if scope == SettingsScopeProject && len(cur) > maxProjectSettingsBytes {
		return fmt.Errorf("Project settings file exceeds %d bytes", maxProjectSettingsBytes)
	}
	var current *string
	if cur != nil {
		v := string(cur)
		current = &v
	}
	next := update(current)
	if next == nil {
		return nil
	}
	if scope == SettingsScopeProject && len(*next) > maxProjectSettingsBytes {
		return fmt.Errorf("Project settings file exceeds %d bytes", maxProjectSettingsBytes)
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	tmpFile, e := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if e != nil {
		return e
	}
	tmp := tmpFile.Name()
	defer os.Remove(tmp)
	if e = tmpFile.Chmod(0600); e != nil {
		tmpFile.Close()
		return e
	}
	if _, e = tmpFile.WriteString(*next); e != nil {
		tmpFile.Close()
		return e
	}
	if e = tmpFile.Sync(); e != nil {
		tmpFile.Close()
		return e
	}
	if e = tmpFile.Close(); e != nil {
		return e
	}
	return os.Rename(tmp, path)
}

type InMemorySettingsStorage struct {
	mu              sync.Mutex
	global, project *string
}

func (s *InMemorySettingsStorage) slot(scope SettingsScope) **string {
	if scope == SettingsScopeProject {
		return &s.project
	}
	return &s.global
}
func (s *InMemorySettingsStorage) Read(scope SettingsScope) (*string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := *s.slot(scope)
	if v == nil {
		return nil, nil
	}
	x := *v
	return &x, nil
}
func (s *InMemorySettingsStorage) WithLock(scope SettingsScope, fn func(*string) *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if next := fn(*s.slot(scope)); next != nil {
		*s.slot(scope) = next
	}
	return nil
}

// resolveWithMissing resolves existing symlinks while preserving a missing tail.
func resolveWithMissing(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(absolute)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent, name := filepath.Dir(absolute), filepath.Base(absolute)
		if parent == absolute {
			return "", err
		}
		missing = append(missing, name)
		absolute = parent
	}
}

func acquireSettingsLock(path string) (func(), error) {
	lockPath := path + ".lock"
	for attempt := 0; attempt < 10; attempt++ {
		err := os.Mkdir(lockPath, 0700)
		if err == nil {
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if attempt < 9 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	return nil, fmt.Errorf("Failed to acquire settings lock: lock already held: %s", lockPath)
}
