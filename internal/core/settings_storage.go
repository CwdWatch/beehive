package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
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
func (s *FileSettingsStorage) path(scope SettingsScope) string {
	if scope == SettingsScopeProject {
		return s.ProjectPath
	}
	return s.GlobalPath
}
func (s *FileSettingsStorage) Read(scope SettingsScope) (*string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, e := os.ReadFile(s.path(scope))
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
	path := s.path(scope)
	cur, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		e = nil
	}
	if e != nil {
		return e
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
	tmp := fmt.Sprintf("%s.tmp%d", path, os.Getpid())
	if e = os.WriteFile(tmp, []byte(*next), 0600); e != nil {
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
	*s.slot(scope) = fn(*s.slot(scope))
	return nil
}
