package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const SupervisorConfigFileName = "supervisor-config"

type PersistedSupervisorConfig struct {
	Version           uint32                    `json:"version"`
	SocketPath        string                    `json:"socketPath"`
	DefaultSessionDir *string                   `json:"defaultSessionDir,omitempty"`
	Bindings          map[string]sessionBinding `json:"sessionBindings,omitempty"`
}
type TempSync uint8

const (
	TempSynced TempSync = iota
	TempUnsynced
)

func WorkerLaunchEnv(agentDir, supervisorSocket, instanceID string, d WorkerDescriptor) map[string]string {
	cwd := "/"
	var script *string
	if raw := d.CreateCommand.Rest["cwd"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &cwd)
	}
	if raw := d.CreateCommand.Rest["script"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &script)
	}
	env := map[string]string{WorkerRoleEnv: "1", WorkerTokenEnv: d.AuthenticationToken, WorkerInstanceIDEnv: instanceID, WorkerActiveSessionIDEnv: d.RootActiveSessionID, SessionLeaseOwnerIDEnv: d.RootActiveSessionID, WorkerSupervisorSocketEnv: supervisorSocket, WorkerSocketEnv: d.SocketPath, WorkerRecoveryJournalEnv: d.RecoveryJournalPath, WorkerCwdEnv: cwd, AgentDirEnv: agentDir}
	if script != nil {
		env[WorkerScriptEnv] = *script
	}
	if d.OrphanProcessJournalPath != nil {
		env[core.OrphanProcessJournalEnv] = *d.OrphanProcessJournalPath
	}
	if d.SessionDir != "" {
		env[SessionDirEnv] = d.SessionDir
	}
	if d.TelemetryDisabled != nil && *d.TelemetryDisabled {
		env[WorkerTelemetryDisabledEnv] = "1"
	}
	return env
}
func CreateCommandPayload(d WorkerCreateCommand) map[string]any {
	out := map[string]any{"type": "create"}
	if d.SessionPath != nil {
		out["sessionPath"] = *d.SessionPath
	}
	if d.NoSession != nil {
		out["noSession"] = *d.NoSession
	}
	for k, v := range d.Rest {
		out[k] = json.RawMessage(v)
	}
	return out
}
func ValidateDescriptor(d WorkerDescriptor, socketPath string) error {
	if d.Version != 2 {
		return fmt.Errorf("unsupported worker descriptor version %d", d.Version)
	}
	if normalizeDescriptorPath(d.SupervisorSocketPath) != normalizeDescriptorPath(socketPath) {
		return errors.New("worker descriptor belongs to another supervisor socket")
	}
	if d.WorkerID == "" || d.PID == 0 || d.SocketPath == "" || d.AuthenticationToken == "" || d.RootActiveSessionID == "" {
		return errors.New("worker descriptor is missing required fields")
	}
	return nil
}
func normalizeDescriptorPath(s string) string {
	return strings.TrimRight(s, "/")
}
func DescriptorDir(agentDir, socketPath string) string {
	return filepath.Join(agentDir, "daemon-workers", HashKey(socketPath, 12))
}
func WriteFileAtomic(path string, content []byte) error {
	return writeFileAtomic(path, content, TempSynced)
}
func WriteFileAtomicUnsynced(path string, content []byte) error {
	return writeFileAtomic(path, content, TempUnsynced)
}
func writeFileAtomic(path string, content []byte, syncMode TempSync) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	temp := strings.TrimSuffix(path, filepath.Ext(path)) + fmt.Sprintf(".tmp-%d", os.Getpid())
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create %s: %w", temp, err)
	}
	_, err = f.Write(content)
	if err == nil && syncMode == TempSynced {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	_ = os.Chmod(temp, 0600)
	if err = os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("persist %s: %w", path, err)
	}
	return nil
}
func PersistWorker(path string, d WorkerDescriptor) error {
	d.UpdatedAt = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	data, err := marshalWorkerDescriptorPretty(workerProcessDescriptor(d))
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data)
}

func marshalWorkerDescriptorPretty(d WorkerProcessDescriptor) ([]byte, error) {
	if len(bytes.TrimSpace(d.CreateCommand)) > 0 {
		raw := bytes.TrimSpace(d.CreateCommand)
		if !json.Valid(raw) {
			return nil, errors.New("invalid create command")
		}
		if err := types.ValidateSerdeJSONNumbers(raw); err != nil {
			return nil, err
		}
		value, err := types.NormalizeSerdeJSONValue(raw)
		if err != nil {
			return nil, err
		}
		d.CreateCommand = value
	}
	rest := types.NewOrderedObject()
	for _, key := range d.Rest.Keys {
		raw := bytes.TrimSpace(d.Rest.Values[key])
		if !json.Valid(raw) {
			return nil, fmt.Errorf("invalid descriptor field %q", key)
		}
		if err := types.ValidateSerdeJSONNumbers(raw); err != nil {
			return nil, err
		}
		value, err := types.NormalizeSerdeJSONValue(raw)
		if err != nil {
			return nil, err
		}
		rest.Set(key, value)
	}
	d.Rest = rest
	data, err := marshalSessionLine(d)
	if err != nil {
		return nil, err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, data, "", "  "); err != nil {
		return nil, err
	}
	return pretty.Bytes(), nil
}
func workerProcessDescriptor(d WorkerDescriptor) WorkerProcessDescriptor {
	ccMap := types.NewOrderedObject()
	if d.CreateCommand.SessionPath != nil {
		value, _ := json.Marshal(*d.CreateCommand.SessionPath)
		ccMap.Set("sessionPath", value)
	}
	if d.CreateCommand.NoSession != nil {
		value, _ := json.Marshal(*d.CreateCommand.NoSession)
		ccMap.Set("noSession", value)
	}
	seen := make(map[string]bool, len(d.CreateCommand.RestKeys))
	for _, k := range d.CreateCommand.RestKeys {
		if value, ok := d.CreateCommand.Rest[k]; ok {
			ccMap.Set(k, value)
			seen[k] = true
		}
	}
	for _, k := range orderedKeys(d.CreateCommand.Rest) {
		if !seen[k] {
			ccMap.Set(k, d.CreateCommand.Rest[k])
		}
	}
	cc, _ := json.Marshal(ccMap)
	rest := types.NewOrderedObject()
	for _, k := range d.RestKeys {
		if value, ok := d.Rest[k]; ok {
			rest.Set(k, value)
		}
	}
	for _, k := range orderedKeys(d.Rest) {
		if _, ok := rest.Values[k]; !ok {
			rest.Set(k, d.Rest[k])
		}
	}
	var sessFile, sessDir *string
	if d.SessionFile != "" {
		v := d.SessionFile
		sessFile = &v
	}
	if d.SessionDir != "" {
		v := d.SessionDir
		sessDir = &v
	}
	return WorkerProcessDescriptor{Version: d.Version, WorkerID: d.WorkerID, PID: d.PID, ProcessStartID: d.ProcessStartID, SocketPath: d.SocketPath, RecoveryJournalPath: d.RecoveryJournalPath, OrphanProcessJournalPath: d.OrphanProcessJournalPath, SupervisorSocketPath: d.SupervisorSocketPath, AuthenticationToken: d.AuthenticationToken, WorkerInstanceID: d.WorkerInstanceID, RootActiveSessionID: d.RootActiveSessionID, OwnerClientID: d.OwnerClientID, RootSessionID: d.RootSessionID, SessionFile: sessFile, SessionDir: sessDir, TelemetryDisabled: d.TelemetryDisabled, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, Lifecycle: d.Lifecycle, CreateCommand: cc, ConsecutiveFailures: d.ConsecutiveFailures, StopRequestedAt: d.StopRequestedAt, ArchiveOnStop: d.ArchiveOnStop, LastFailureAt: d.LastFailureAt, LastError: d.LastError, Rest: rest}
}
func orderedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func (d *WorkerProcessDescriptor) UnmarshalJSON(data []byte) error {
	known := map[string]bool{"version": true, "workerId": true, "pid": true, "processStartId": true, "socketPath": true, "recoveryJournalPath": true, "orphanProcessJournalPath": true, "supervisorSocketPath": true, "authenticationToken": true, "workerInstanceId": true, "rootActiveSessionId": true, "ownerClientId": true, "rootSessionId": true, "sessionFile": true, "sessionDir": true, "telemetryDisabled": true, "createdAt": true, "updatedAt": true, "lifecycle": true, "createCommand": true, "consecutiveFailures": true, "stopRequestedAt": true, "archiveOnStop": true, "lastFailureAt": true, "lastError": true}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("expected worker descriptor object")
	}
	object := types.NewOrderedObject()
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		if _, exists := object.Values[key]; exists && known[key] {
			return fmt.Errorf("duplicate worker descriptor field %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if !known[key] || key == "createCommand" {
			if err := types.ValidateSerdeJSONNumbers(value); err != nil {
				return err
			}
			value, err = types.NormalizeSerdeJSONValue(value)
			if err != nil {
				return err
			}
		}
		object.Set(key, value)
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	fields := types.NewOrderedObject()
	for _, key := range object.Keys {
		if known[key] {
			fields.Set(key, object.Values[key])
		}
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type plain WorkerProcessDescriptor
	var parsed plain
	if err := json.Unmarshal(filtered, &parsed); err != nil {
		return err
	}
	switch parsed.Lifecycle {
	case "starting", "ready", "recovering", "failed":
	default:
		return fmt.Errorf("invalid worker lifecycle %q", parsed.Lifecycle)
	}
	for _, key := range []string{"version", "workerId", "pid", "socketPath", "recoveryJournalPath", "supervisorSocketPath", "authenticationToken", "rootActiveSessionId", "createdAt", "updatedAt", "lifecycle", "createCommand", "consecutiveFailures"} {
		value, ok := object.Values[key]
		if !ok || string(value) == "null" {
			return fmt.Errorf("missing or null worker descriptor field %q", key)
		}
	}
	var create types.OrderedObject
	if err := json.Unmarshal(parsed.CreateCommand, &create); err != nil {
		return fmt.Errorf("invalid create command: %w", err)
	}
	var sessionPath *string
	var noSession *bool
	for key, target := range map[string]any{"sessionPath": &sessionPath, "noSession": &noSession} {
		if value, ok := create.Values[key]; ok {
			if err := json.Unmarshal(value, target); err != nil {
				return fmt.Errorf("invalid create command: %w", err)
			}
		}
	}
	*d = WorkerProcessDescriptor(parsed)
	d.Rest = types.NewOrderedObject()
	for _, k := range object.Keys {
		if !known[k] {
			d.Rest.Set(k, object.Values[k])
		}
	}
	return nil
}
func decodeWorkerDescriptor(data []byte) (WorkerDescriptor, error) {
	var p WorkerProcessDescriptor
	if err := json.Unmarshal(data, &p); err != nil {
		return WorkerDescriptor{}, err
	}
	var cc WorkerCreateCommand
	if len(p.CreateCommand) > 0 {
		var create types.OrderedObject
		if json.Unmarshal(p.CreateCommand, &create) == nil {
			cc.Rest = map[string]json.RawMessage{}
			for _, k := range create.Keys {
				switch k {
				case "sessionPath":
					_ = json.Unmarshal(create.Values[k], &cc.SessionPath)
				case "noSession":
					_ = json.Unmarshal(create.Values[k], &cc.NoSession)
				default:
					cc.Rest[k] = create.Values[k]
					cc.RestKeys = append(cc.RestKeys, k)
				}
			}
		}
	}
	d := WorkerDescriptor{Version: p.Version, WorkerID: p.WorkerID, PID: p.PID, ProcessStartID: p.ProcessStartID, SocketPath: p.SocketPath, RecoveryJournalPath: p.RecoveryJournalPath, OrphanProcessJournalPath: p.OrphanProcessJournalPath, SupervisorSocketPath: p.SupervisorSocketPath, AuthenticationToken: p.AuthenticationToken, WorkerInstanceID: p.WorkerInstanceID, RootActiveSessionID: p.RootActiveSessionID, OwnerClientID: p.OwnerClientID, RootSessionID: p.RootSessionID, SessionFile: descriptorValueString(p.SessionFile), SessionDir: descriptorValueString(p.SessionDir), TelemetryDisabled: p.TelemetryDisabled, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, Lifecycle: p.Lifecycle, CreateCommand: cc, ConsecutiveFailures: p.ConsecutiveFailures, StopRequestedAt: p.StopRequestedAt, ArchiveOnStop: p.ArchiveOnStop, LastFailureAt: p.LastFailureAt, LastError: p.LastError, Rest: p.Rest.Values, RestKeys: p.Rest.Keys}
	return d, nil
}

func LoadDescriptors(dir, socketPath string) ([]WorkerDescriptor, error) {
	return loadDescriptors(dir, socketPath, "")
}

// loadDescriptors scopes errors to a session when target is non-empty. A descriptor whose
// damaged contents do not expose a session path is reported by the boot scan instead.
func loadDescriptors(dir, socketPath, target string) ([]WorkerDescriptor, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read worker descriptor directory %s: %w", dir, err)
	}
	out := make([]WorkerDescriptor, 0)
	var failures []error
	for _, entry := range entries {
		name := entry.Name()
		if name == SupervisorConfigFileName || filepath.Ext(name) != ".json" {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			if target == "" {
				failures = append(failures, fmt.Errorf("read worker descriptor %s: %w", path, err))
			}
			continue
		}
		if target != "" {
			var identity struct {
				SessionFile   string `json:"sessionFile"`
				CreateCommand struct {
					SessionPath *string `json:"sessionPath"`
				} `json:"createCommand"`
			}
			_ = json.Unmarshal(data, &identity)
			file := identity.SessionFile
			if file == "" && identity.CreateCommand.SessionPath != nil {
				file = *identity.CreateCommand.SessionPath
			}
			if _, pendingFile, _, ok := ReadIdentityPending(path); ok {
				file = pendingFile
			}
			if file == "" || CanonicalSessionPath(file) != CanonicalSessionPath(target) {
				continue
			}
		}
		d, err := decodeWorkerDescriptor(data)
		if err != nil {
			failures = append(failures, fmt.Errorf("decode worker descriptor %s: %w", path, err))
			continue
		}
		if err := ValidateDescriptor(d, socketPath); err != nil {
			failures = append(failures, fmt.Errorf("validate worker descriptor %s: %w", path, err))
			continue
		}
		BackfillOrphanJournalPath(dir, &d)
		out = append(out, d)
	}
	return out, errors.Join(failures...)
}
func descriptorValueString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func BackfillOrphanJournalPath(dir string, d *WorkerDescriptor) {
	if d.OrphanProcessJournalPath == nil {
		p := orphanJournalPath(dir, d.WorkerID)
		d.OrphanProcessJournalPath = &p
	}
}
func LoadSupervisorConfig(path, socketPath string) *PersistedSupervisorConfig {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var c PersistedSupervisorConfig
	if json.Unmarshal(data, &c) != nil || c.Version != 1 || normalizeDescriptorPath(c.SocketPath) != normalizeDescriptorPath(socketPath) {
		return nil
	}
	return &c
}
func PersistSupervisorConfig(path string, c PersistedSupervisorConfig) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomicUnsynced(path, data)
}
func identityPendingPath(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".identity-pending"
}
func WriteIdentityPending(path, sessionID, sessionFile, movedAt string) error {
	data, err := json.Marshal(map[string]string{"sessionId": sessionID, "sessionFile": sessionFile, "movedAt": movedAt})
	if err != nil {
		return err
	}
	return WriteFileAtomic(identityPendingPath(path), data)
}
func ReadIdentityPending(path string) (string, string, string, bool) {
	data, err := os.ReadFile(identityPendingPath(path))
	if err != nil {
		return "", "", "", false
	}
	var v struct {
		SessionID   string `json:"sessionId"`
		SessionFile string `json:"sessionFile"`
		MovedAt     string `json:"movedAt"`
	}
	if json.Unmarshal(data, &v) != nil {
		return "", "", "", false
	}
	return v.SessionID, v.SessionFile, v.MovedAt, true
}
func ClearIdentityPending(path string) error {
	err := os.Remove(identityPendingPath(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
