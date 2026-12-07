package core

import (
	"bytes"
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
	s.records = readMcpConnectionRecords(s.Path)
}

// readMcpConnectionRecords applies the file-level schema before filtering invalid records.
func readMcpConnectionRecords(path string) map[string]McpConnectionRecord {
	records := map[string]McpConnectionRecord{}
	data, err := os.ReadFile(path)
	if err != nil {
		return records
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(data, &root) != nil || root == nil {
		return records
	}
	for key := range root {
		if key != "version" && key != "connections" {
			return records
		}
	}
	var version uint8
	if json.Unmarshal(root["version"], &version) != nil || version != 1 {
		return records
	}
	var entries map[string]json.RawMessage
	if raw, ok := root["connections"]; ok {
		if json.Unmarshal(raw, &entries) != nil || entries == nil {
			return records
		}
	}
	for id, raw := range entries {
		var fields map[string]json.RawMessage
		var record McpConnectionRecord
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return map[string]McpConnectionRecord{}
		}
		// Serde ignores unknown fields using exact names; encoding/json matches struct
		// fields case-insensitively, so discard unknown names before decoding.
		for key := range fields {
			switch key {
			case "connectionId", "serviceId", "endpoint", "label", "status", "createdAt", "updatedAt", "verifiedAt", "toolCount", "lastError", "attemptId":
			default:
				delete(fields, key)
			}
		}
		filtered, err := json.Marshal(fields)
		if err != nil || json.Unmarshal(filtered, &record) != nil {
			return map[string]McpConnectionRecord{}
		}
		for _, key := range []string{"connectionId", "serviceId", "endpoint", "label", "status", "createdAt", "updatedAt"} {
			if value, ok := fields[key]; !ok || string(value) == "null" {
				return map[string]McpConnectionRecord{}
			}
		}
		if (record.Status != McpConnectionConnected && record.Status != McpConnectionPending && record.Status != McpConnectionError) || (record.ToolCount != nil && *record.ToolCount < 0) {
			return map[string]McpConnectionRecord{}
		}
		if id == record.ConnectionID && mcpConnectionRecordValid(record) {
			records[id] = record
		}
	}
	return records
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
		next = readMcpConnectionRecords(s.Path)
	}
	fn(next)
	if s.Path != "" {
		if e := os.MkdirAll(filepath.Dir(s.Path), 0700); e != nil {
			return e
		}
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if e := encoder.Encode(struct {
			Version     uint8                          `json:"version"`
			Connections map[string]McpConnectionRecord `json:"connections"`
		}{1, next}); e != nil {
			return e
		}
		b := bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))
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
