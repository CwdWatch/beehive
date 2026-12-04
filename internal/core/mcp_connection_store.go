package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type McpConnectionStatus string

const (
	McpConnectionConnected McpConnectionStatus = "connected"
	McpConnectionPending   McpConnectionStatus = "pending"
	McpConnectionError     McpConnectionStatus = "error"
)

func (s McpConnectionStatus) AsString() string { return string(s) }

type McpConnectionRecord struct {
	ConnectionID string              `json:"connectionId"`
	ServiceID    string              `json:"serviceId"`
	Endpoint     string              `json:"endpoint"`
	Label        string              `json:"label"`
	Status       McpConnectionStatus `json:"status"`
	CreatedAt    uint64              `json:"createdAt"`
	UpdatedAt    uint64              `json:"updatedAt"`
	VerifiedAt   *uint64             `json:"verifiedAt,omitempty"`
	ToolCount    *int                `json:"toolCount,omitempty"`
	LastError    *string             `json:"lastError,omitempty"`
	AttemptID    *string             `json:"attemptId,omitempty"`
}
type McpConnectionStore struct {
	mu      sync.Mutex
	Path    string
	records map[string]McpConnectionRecord
}

func NewMcpConnectionStore(path string) *McpConnectionStore {
	s := &McpConnectionStore{Path: path, records: map[string]McpConnectionRecord{}}
	s.Load()
	return s
}
func NewInMemoryMcpConnectionStore() *McpConnectionStore {
	return &McpConnectionStore{records: map[string]McpConnectionRecord{}}
}
func (s *McpConnectionStore) Load() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Path == "" {
		return
	}
	s.records = map[string]McpConnectionRecord{}
	data, e := os.ReadFile(s.Path)
	if e != nil {
		return
	}
	var f struct {
		Version     uint8                          `json:"version"`
		Connections map[string]McpConnectionRecord `json:"connections"`
	}
	if json.Unmarshal(data, &f) != nil || f.Version != 1 {
		return
	}
	s.records = map[string]McpConnectionRecord{}
	for id, r := range f.Connections {
		if id == r.ConnectionID && mcpConnectionRecordValid(r) {
			s.records[id] = r
		}
	}
}
func mcpConnectionRecordValid(r McpConnectionRecord) bool {
	return r.ConnectionID != "" && r.ServiceID != "" && r.Endpoint != "" && r.Label != "" && r.CreatedAt > 0 && r.UpdatedAt > 0
}
func (s *McpConnectionStore) Records() []McpConnectionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]McpConnectionRecord, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectionID < out[j].ConnectionID })
	return out
}
func (s *McpConnectionStore) Get(id string) (McpConnectionRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[id]
	return r, ok
}
func (s *McpConnectionStore) Remove(id string) error {
	return s.mutate(func(m map[string]McpConnectionRecord) { delete(m, id) })
}
func (s *McpConnectionStore) ApplyVerifyResult(record McpConnectionRecord, stillCurrent bool) (bool, error) {
	committed := false
	e := s.mutate(func(m map[string]McpConnectionRecord) {
		old, ok := m[record.ConnectionID]
		if !stillCurrent {
			return
		}
		if !ok || old.AttemptID == nil {
			m[record.ConnectionID] = record
			committed = true
		}
	})
	return committed, e
}
func (s *McpConnectionStore) mutate(fn func(map[string]McpConnectionRecord)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Path != "" {
		if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
			return err
		}
		lock, err := AcquireLockDir(s.Path, 10*time.Second)
		if err != nil {
			return fmt.Errorf("connection store lock: %w", err)
		}
		defer lock.Close()
	}
	next := make(map[string]McpConnectionRecord, len(s.records))
	for k, v := range s.records {
		next[k] = v
	}
	if s.Path != "" {
		next = make(map[string]McpConnectionRecord)
		if b, e := os.ReadFile(s.Path); e == nil {
			var f struct {
				Version     uint8                          `json:"version"`
				Connections map[string]McpConnectionRecord `json:"connections"`
			}
			if json.Unmarshal(b, &f) == nil && f.Version == 1 {
				next = make(map[string]McpConnectionRecord, len(f.Connections))
				for id, record := range f.Connections {
					if id == record.ConnectionID && mcpConnectionRecordValid(record) {
						next[id] = record
					}
				}
			}
		}
	}
	fn(next)
	if s.Path != "" {
		if e := os.MkdirAll(filepath.Dir(s.Path), 0700); e != nil {
			return e
		}
		b, e := json.MarshalIndent(struct {
			Version     uint8                          `json:"version"`
			Connections map[string]McpConnectionRecord `json:"connections"`
		}{1, next}, "", "  ")
		if e != nil {
			return e
		}
		tmp, e := os.CreateTemp(filepath.Dir(s.Path), ".mcp-connections-")
		if e != nil {
			return e
		}
		name := tmp.Name()
		defer os.Remove(name)
		if e = tmp.Chmod(0600); e == nil {
			_, e = tmp.Write(b)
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
		if e = os.Rename(name, s.Path); e != nil {
			return e
		}
		dir, e := os.Open(filepath.Dir(s.Path))
		if e != nil {
			return e
		}
		e = dir.Sync()
		closeErr := dir.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
	}
	s.records = next
	return nil
}
func NewPendingMcpConnectionRecord(connectionID, serviceID, label, endpoint string) McpConnectionRecord {
	now := uint64(time.Now().UnixMilli())
	return McpConnectionRecord{ConnectionID: connectionID, ServiceID: serviceID, Endpoint: endpoint, Label: label, Status: McpConnectionPending, CreatedAt: now, UpdatedAt: now}
}
