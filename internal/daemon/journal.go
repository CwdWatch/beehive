package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"unicode/utf8"

	core "github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const RecoveryJournalSuffix = ".recovery.jsonl"
const OrphanJournalSuffix = ".orphans.jsonl"

func orphanJournalPath(dir, workerID string) string {
	return filepath.Join(dir, workerID+OrphanJournalSuffix)
}

// appendRecord writes one JSONL record and syncs it before returning.
func appendRecord(path string, record any) error { return appendRecords(path, []any{record}) }

// appendRecords batches encoded records into one write and durable sync.
func appendRecords(path string, records []any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create journal directory: %w", err)
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return fmt.Errorf("open journal %s: %w", path, e)
	}
	defer f.Close()
	var b bytes.Buffer
	for _, r := range records {
		if e = encodeJournalRecord(&b, r); e != nil {
			return e
		}
	}
	if _, e = f.Write(b.Bytes()); e != nil {
		return e
	}
	return f.Sync()
}

// encodeJournalRecord retains serde_json's literal U+2028 and U+2029 encoding.
func encodeJournalRecord(w io.Writer, record any) error {
	data, err := marshalSessionLine(record)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

// decodeJournalLines validates complete UTF-8 JSONL; an unterminated malformed trailing fragment is ignored.
func decodeJournalLines(data []byte) ([]json.RawMessage, error) {
	parts := bytes.Split(data, []byte("\n"))
	terminated := len(data) > 0 && data[len(data)-1] == '\n'
	out := make([]json.RawMessage, 0, len(parts))
	for i, line := range parts {
		final := i == len(parts)-1
		if final && terminated {
			continue
		}
		if !utf8.Valid(line) {
			if final && !terminated && incompleteJSON(line) {
				continue
			}
			return nil, fmt.Errorf("invalid UTF-8 in journal record")
		}
		if final && !terminated && incompleteJSON(line) {
			continue
		}
		out = append(out, append(json.RawMessage(nil), line...))
	}
	return out, nil
}

func incompleteJSON(line []byte) bool {
	var value json.RawMessage
	err := json.Unmarshal(line, &value)
	var syntax *json.SyntaxError
	return errors.As(err, &syntax) && syntax.Error() == "unexpected end of JSON input"
}

// rewriteRecords atomically publishes a compacted journal.
func rewriteRecords(path string, records []any) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	tmp := path + fmt.Sprintf(".tmp-%d", os.Getpid())
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	for _, r := range records {
		if e = encodeJournalRecord(f, r); e != nil {
			f.Close()
			os.Remove(tmp)
			return e
		}
	}
	if e = f.Sync(); e != nil {
		f.Close()
		os.Remove(tmp)
		return e
	}
	if e = f.Close(); e != nil {
		os.Remove(tmp)
		return e
	}
	if e = os.Rename(tmp, path); e != nil {
		os.Remove(tmp)
		return e
	}
	return nil
}
func tailIsTorn(path string) (bool, error) {
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return false, e
	}
	if info.Size() == 0 {
		return false, nil
	}
	var tail [1]byte
	if _, e = f.ReadAt(tail[:], info.Size()-1); e != nil {
		return false, e
	}
	return tail[0] != '\n', nil
}

// WorkerTurnInFlight identifies the admitted batch of an unfinished turn.
type WorkerTurnInFlight struct {
	ID       string   `json:"id"`
	InputIDs []string `json:"inputIds"`
}

// WorkerRecoveryRecord captures the last operation and busy state for one active session.
type WorkerRecoveryRecord struct {
	InFlight        *WorkerTurnInFlight `json:"inFlight,omitempty"`
	ActiveSessionID string              `json:"activeSessionId"`
	SessionID       string              `json:"sessionId"`
	SessionFile     *string             `json:"sessionFile,omitempty"`
	Busy            bool                `json:"busy"`
	Operation       string              `json:"operation"`
	RecordedAt      *string             `json:"recordedAt"`
}

func parseWorkerRecords(path string) (map[string]WorkerRecoveryRecord, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]WorkerRecoveryRecord{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read journal %s: %w", path, err)
	}
	lines, err := decodeJournalLines(data)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]WorkerRecoveryRecord)
	for _, line := range lines {
		if len(line) == 0 || string(line) == "null" {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(line, &fields) != nil {
			continue
		}
		var record WorkerRecoveryRecord
		valid := true
		for name, target := range map[string]any{
			"activeSessionId": &record.ActiveSessionID,
			"sessionId":       &record.SessionID,
			"busy":            &record.Busy,
			"operation":       &record.Operation,
			"recordedAt":      &record.RecordedAt,
		} {
			value, ok := fields[name]
			if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, target) != nil {
				valid = false
				break
			}
		}
		if value, ok := fields["sessionFile"]; ok && json.Unmarshal(value, &record.SessionFile) != nil {
			valid = false
		}
		if value, ok := fields["inFlight"]; ok && json.Unmarshal(value, &record.InFlight) != nil {
			valid = false
		}
		if valid {
			latest[record.ActiveSessionID] = record
		}
	}
	return latest, nil
}

// ReadLatestWorkerRecords returns the last durable record for each active session.
func ReadLatestWorkerRecords(path string) ([]WorkerRecoveryRecord, error) {
	latest, err := parseWorkerRecords(path)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(latest))
	for id := range latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]WorkerRecoveryRecord, 0, len(ids))
	for _, id := range ids {
		out = append(out, latest[id])
	}
	return out, nil
}

// ReadInterrupted reports whether the latest durable verdict proves work was in flight.
func ReadInterrupted(path string) bool {
	records, err := ReadLatestWorkerRecords(path)
	if err != nil {
		return false
	}
	for _, r := range records {
		if r.Busy {
			return true
		}
	}
	return false
}

func latestBusyRecordedAt(records []WorkerRecoveryRecord) *string {
	var latest *string
	for i := range records {
		r := &records[i]
		if r.Busy && r.RecordedAt != nil && (latest == nil || *r.RecordedAt > *latest) {
			value := *r.RecordedAt
			latest = &value
		}
	}
	return latest
}

type WorkerRecoveryJournal struct {
	path           string
	latest         map[string]WorkerRecoveryRecord
	queueSnapshots map[string]WorkerQueueSnapshotRecord
	writeOwner     *JournalWriteOwner
}

func OpenWorkerRecoveryJournal(path string) (*WorkerRecoveryJournal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	owner, err := openJournalWriteOwner(path)
	if err != nil {
		return nil, err
	}
	latest, err := parseWorkerRecords(path)
	if err != nil {
		_ = owner.Close()
		return nil, err
	}
	queueSnapshots, err := readQueueSnapshots(path)
	if err != nil {
		_ = owner.Close()
		return nil, err
	}
	journal := &WorkerRecoveryJournal{path: path, latest: latest, queueSnapshots: queueSnapshots, writeOwner: owner}
	if torn, e := tailIsTorn(path); e != nil {
		_ = journal.Close()
		return nil, e
	} else if torn {
		if err = journal.compact(); err != nil {
			_ = journal.Close()
			return nil, err
		}
	}
	runtime.SetFinalizer(journal, func(j *WorkerRecoveryJournal) { _ = j.Close() })
	return journal, nil
}

// JournalWriteOwner holds the stable sidecar lock for the lifetime of a writer.
type JournalWriteOwner struct{ file *os.File }

func openJournalWriteOwner(path string) (*JournalWriteOwner, error) {
	lockPath := path + ".writer-lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open journal ownership %s: %w", path, err)
	}
	if err = core.TryLockExclusive(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("acquire journal ownership %s: %w", path, err)
	}
	return &JournalWriteOwner{file: file}, nil
}
func (o *JournalWriteOwner) Close() error {
	if o == nil || o.file == nil {
		return nil
	}
	unlockErr := core.UnlockFile(o.file)
	closeErr := o.file.Close()
	o.file = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
func (j *WorkerRecoveryJournal) Close() error {
	if j == nil {
		return nil
	}
	runtime.SetFinalizer(j, nil)
	if j.writeOwner == nil {
		return nil
	}
	err := j.writeOwner.Close()
	j.writeOwner = nil
	return err
}

// RecordTurn tracks the batch selected for an active turn in the lifecycle journal.
func (j *WorkerRecoveryJournal) RecordTurn(activeSessionID, sessionID string, sessionFile *string, turn *WorkerTurnInFlight, busy bool, operation string) error {
	at := NowISO()
	rec := WorkerRecoveryRecord{ActiveSessionID: activeSessionID, SessionID: sessionID, SessionFile: cloneString(sessionFile), Busy: busy, Operation: operation, RecordedAt: &at, InFlight: turn}
	if err := appendRecord(j.path, rec); err != nil {
		return err
	}
	j.latest[activeSessionID] = rec
	for _, entry := range j.latest {
		if entry.Busy {
			return nil
		}
	}
	return j.compact()
}

func (j *WorkerRecoveryJournal) GetLatest() []WorkerRecoveryRecord {
	ids := make([]string, 0, len(j.latest))
	for id := range j.latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]WorkerRecoveryRecord, 0, len(ids))
	for _, id := range ids {
		record := j.latest[id]
		record.SessionFile = cloneString(record.SessionFile)
		out = append(out, record)
	}
	return out
}
func (j *WorkerRecoveryJournal) Record(activeSessionID, sessionID string, sessionFile *string, busy bool, operation string) error {
	if prev, ok := j.latest[activeSessionID]; ok && prev.SessionID == sessionID && prev.Busy == busy && prev.Operation == operation && sameString(prev.SessionFile, sessionFile) {
		return nil
	}
	recordedAt := NowISO()
	record := WorkerRecoveryRecord{ActiveSessionID: activeSessionID, SessionID: sessionID, SessionFile: cloneString(sessionFile), Busy: busy, Operation: operation, RecordedAt: &recordedAt, InFlight: j.latest[activeSessionID].InFlight}
	if err := appendRecord(j.path, record); err != nil {
		return err
	}
	j.latest[activeSessionID] = record
	allIdle := true
	for _, entry := range j.latest {
		if entry.Busy {
			allIdle = false
			break
		}
	}
	if allIdle {
		return j.compact()
	}
	return nil
}
func (j *WorkerRecoveryJournal) compact() error {
	ids := make([]string, 0, len(j.latest))
	for id := range j.latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	records := make([]any, 0, len(j.latest)+len(j.queueSnapshots))
	for _, id := range ids {
		records = append(records, j.latest[id])
	}
	ids = ids[:0]
	for id := range j.queueSnapshots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		records = append(records, j.queueSnapshots[id])
	}
	return rewriteRecords(j.path, records)
}

func cloneString(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
func cloneQueueItems(items []WorkerQueueItemRecord) []WorkerQueueItemRecord {
	if items == nil {
		return nil
	}
	out := make([]WorkerQueueItemRecord, len(items))
	for i, item := range items {
		item.Priority = append(json.RawMessage(nil), item.Priority...)
		item.CustomMessage = append(json.RawMessage(nil), item.CustomMessage...)
		item.Preview = cloneString(item.Preview)
		item.QueueKey = cloneString(item.QueueKey)
		if item.Images != nil {
			images := make([]json.RawMessage, len(item.Images))
			for j, image := range item.Images {
				images[j] = append(json.RawMessage(nil), image...)
			}
			item.Images = images
		}
		out[i] = item
	}
	return out
}

func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

const queueSnapshotRecordType = "queue_snapshot"
const queueSnapshotVersion = 2

type WorkerQueueItemRecord struct {
	InputID       string          `json:"input_id,omitempty"`
	InputIDs      []string        `json:"input_ids,omitempty"`
	Message       string          `json:"message"`
	Priority      json.RawMessage `json:"priority,omitempty"`
	Preview       *string         `json:"preview,omitempty"`
	CustomMessage json.RawMessage `json:"custom_message,omitempty"`
	QueueKey      *string         `json:"queue_key,omitempty"`
	QueueVisible  bool            `json:"queue_visible"`
	Policy        string          `json:"policy"`
	ForcedBatch   bool            `json:"forced_batch"`
	// Go persists expandPromptTemplates=false so recovered prompts retain their admission behavior.
	// Rust has no equivalent field and ignores it when reading the journal.
	SkipPromptTemplates bool              `json:"skip_prompt_templates,omitempty"`
	Images              []json.RawMessage `json:"images,omitempty"`
}

type WorkerQueueSnapshotRecord struct {
	Version         uint32                  `json:"version"`
	Type            string                  `json:"type"`
	ActiveSessionID string                  `json:"active_session_id"`
	Steering        []WorkerQueueItemRecord `json:"steering"`
	FollowUp        []WorkerQueueItemRecord `json:"follow_up"`
	Suspended       bool                    `json:"suspended"`
	RecordedAt      string                  `json:"recorded_at"`
}

func queuePolicyDefault() string { return "queued" }

func parseSnapshotLane(raw json.RawMessage) []WorkerQueueItemRecord {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil {
		return []WorkerQueueItemRecord{}
	}
	out := make([]WorkerQueueItemRecord, 0, len(entries))
	for _, entry := range entries {
		if bytes.Equal(bytes.TrimSpace(entry), []byte("null")) {
			continue
		}
		var message string
		if json.Unmarshal(entry, &message) == nil {
			out = append(out, WorkerQueueItemRecord{Message: message, QueueVisible: true, Policy: queuePolicyDefault(), Images: []json.RawMessage{}})
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(entry, &fields) != nil || fields == nil {
			continue
		}
		messageRaw, ok := fields["message"]
		if !ok || bytes.Equal(bytes.TrimSpace(messageRaw), []byte("null")) {
			continue
		}
		valid := true
		for _, name := range []string{"queue_visible", "policy", "forced_batch", "images"} {
			if value, exists := fields[name]; exists && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				valid = false
			}
		}
		var item = WorkerQueueItemRecord{QueueVisible: true, Policy: queuePolicyDefault(), Images: []json.RawMessage{}}
		// Rust ignores this Go extension, including values other than booleans.
		decoded := struct {
			*WorkerQueueItemRecord
			SkipPromptTemplates json.RawMessage `json:"skip_prompt_templates"`
		}{WorkerQueueItemRecord: &item}
		if !valid || json.Unmarshal(entry, &decoded) != nil {
			continue
		}
		_ = json.Unmarshal(decoded.SkipPromptTemplates, &item.SkipPromptTemplates)
		if len(item.CustomMessage) > 0 && string(item.CustomMessage) != "null" {
			var err error
			item.CustomMessage, err = types.NormalizeSerdeJSONValue(item.CustomMessage)
			if err != nil {
				continue
			}
		} else {
			item.CustomMessage = nil
		}
		if len(item.Priority) > 0 && string(item.Priority) != "null" {
			var priority QueuePriority
			if json.Unmarshal(item.Priority, &priority) != nil {
				continue
			}
			item.Priority, _ = json.Marshal(priority)
		} else {
			item.Priority = nil
		}
		imagesValid := true
		for i, image := range item.Images {
			var fields map[string]json.RawMessage
			if json.Unmarshal(image, &fields) != nil || fields == nil {
				imagesValid = false
				break
			}
			var data, mimeType string
			for name, target := range map[string]*string{"data": &data, "mimeType": &mimeType} {
				value, ok := fields[name]
				if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, target) != nil {
					imagesValid = false
					break
				}
			}
			if !imagesValid {
				break
			}
			item.Images[i], _ = json.Marshal(PromptImage{Data: data, MIMEType: mimeType})
		}
		if !imagesValid {
			continue
		}
		out = append(out, item)
	}
	return out
}

func readQueueSnapshots(path string) (map[string]WorkerQueueSnapshotRecord, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]WorkerQueueSnapshotRecord{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read journal %s: %w", path, err)
	}
	lines, err := decodeJournalLines(data)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]WorkerQueueSnapshotRecord)
	for _, line := range lines {
		var raw map[string]json.RawMessage
		if json.Unmarshal(line, &raw) != nil {
			continue
		}
		var kind string
		_ = json.Unmarshal(raw["type"], &kind)
		if kind != queueSnapshotRecordType {
			continue
		}
		var version uint32
		_ = json.Unmarshal(raw["version"], &version)
		if version != 1 && version != queueSnapshotVersion {
			continue
		}
		var id string
		_ = json.Unmarshal(raw["active_session_id"], &id)
		if value, ok := raw["active_session_id"]; !ok || string(value) == "null" || json.Unmarshal(value, &id) != nil {
			continue
		}
		var suspended bool
		_ = json.Unmarshal(raw["suspended"], &suspended)
		var at string
		_ = json.Unmarshal(raw["recorded_at"], &at)
		latest[id] = WorkerQueueSnapshotRecord{Version: queueSnapshotVersion, Type: queueSnapshotRecordType, ActiveSessionID: id, Steering: parseSnapshotLane(raw["steering"]), FollowUp: parseSnapshotLane(raw["follow_up"]), Suspended: suspended, RecordedAt: at}
	}
	return latest, nil
}

func (j *WorkerRecoveryJournal) ReadQueueSnapshots() (map[string]WorkerQueueSnapshotRecord, error) {
	result := make(map[string]WorkerQueueSnapshotRecord, len(j.queueSnapshots))
	for id, snapshot := range j.queueSnapshots {
		snapshot.Steering = cloneQueueItems(snapshot.Steering)
		snapshot.FollowUp = cloneQueueItems(snapshot.FollowUp)
		result[id] = snapshot
	}
	return result, nil
}
func normalizeQueueSnapshotItems(steering, followUp []WorkerQueueItemRecord) ([]WorkerQueueItemRecord, []WorkerQueueItemRecord, error) {
	steering, followUp = cloneQueueItems(steering), cloneQueueItems(followUp)
	for _, lane := range [][]WorkerQueueItemRecord{steering, followUp} {
		for i := range lane {
			priority := bytes.TrimSpace(lane[i].Priority)
			if len(priority) == 0 || string(priority) == "null" {
				lane[i].Priority = nil
			} else {
				var value QueuePriority
				if err := json.Unmarshal(priority, &value); err != nil {
					return nil, nil, err
				}
				lane[i].Priority, _ = json.Marshal(value)
			}
			raw := bytes.TrimSpace(lane[i].CustomMessage)
			if len(raw) == 0 || string(raw) == "null" {
				lane[i].CustomMessage = nil
				continue
			}
			if !json.Valid(raw) {
				return nil, nil, fmt.Errorf("invalid custom message JSON")
			}
			if err := types.ValidateSerdeJSONNumbers(raw); err != nil {
				return nil, nil, err
			}
			value, err := types.NormalizeSerdeJSONValue(raw)
			if err != nil {
				return nil, nil, err
			}
			lane[i].CustomMessage = value
		}
	}
	return steering, followUp, nil
}

func (j *WorkerRecoveryJournal) RecordQueueSnapshot(activeSessionID string, steering, followUp []WorkerQueueItemRecord, suspended bool) error {
	steering, followUp, err := normalizeQueueSnapshotItems(steering, followUp)
	if err != nil {
		return err
	}
	record := WorkerQueueSnapshotRecord{Version: queueSnapshotVersion, Type: queueSnapshotRecordType, ActiveSessionID: activeSessionID, Steering: steering, FollowUp: followUp, Suspended: suspended, RecordedAt: NowISO()}
	if record.Steering == nil {
		record.Steering = []WorkerQueueItemRecord{}
	}
	if record.FollowUp == nil {
		record.FollowUp = []WorkerQueueItemRecord{}
	}
	if err := appendRecord(j.path, record); err != nil {
		return err
	}
	j.queueSnapshots[activeSessionID] = record
	return nil
}
func (j *WorkerRecoveryJournal) RecordQueueCheckpoint(activeSessionID, sessionID string, sessionFile *string, busy bool, operation string, steering, followUp []WorkerQueueItemRecord, suspended bool) error {
	steering, followUp, err := normalizeQueueSnapshotItems(steering, followUp)
	if err != nil {
		return err
	}
	item := WorkerQueueSnapshotRecord{Version: queueSnapshotVersion, Type: queueSnapshotRecordType, ActiveSessionID: activeSessionID, Steering: steering, FollowUp: followUp, Suspended: suspended, RecordedAt: NowISO()}
	if item.Steering == nil {
		item.Steering = []WorkerQueueItemRecord{}
	}
	if item.FollowUp == nil {
		item.FollowUp = []WorkerQueueItemRecord{}
	}
	var verdict *WorkerRecoveryRecord
	if previous, ok := j.latest[activeSessionID]; !ok || previous.SessionID != sessionID || previous.Busy != busy || previous.Operation != operation || !sameString(previous.SessionFile, sessionFile) {
		verdictRecordedAt := NowISO()
		verdict = &WorkerRecoveryRecord{ActiveSessionID: activeSessionID, SessionID: sessionID, SessionFile: cloneString(sessionFile), Busy: busy, Operation: operation, RecordedAt: &verdictRecordedAt, InFlight: j.latest[activeSessionID].InFlight}
	}
	batch := []any{item}
	if verdict != nil {
		batch = append(batch, verdict)
	}
	if err := appendRecords(j.path, batch); err != nil {
		return err
	}
	j.queueSnapshots[activeSessionID] = item
	if verdict == nil {
		return nil
	}
	j.latest[activeSessionID] = *verdict
	for _, entry := range j.latest {
		if entry.Busy {
			return nil
		}
	}
	return j.compact()
}
