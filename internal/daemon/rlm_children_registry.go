package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// ChildRecord is the supervisor's durable identity and lifecycle snapshot for a child.
type ChildRecord struct {
	ChildID         string
	ActiveSessionID string
	SessionID       *string
	SessionFile     *string
	SessionName     string
	Label           string
	SessionDir      string
	Model           string
	AnswerPreview   *string
	StartedAtMS     uint64
	State           RunState
	Retirement      Retirement
	rlmChildRecordExtra
}

// SupervisorChildSessions tracks live children in creation order and supports durable selectors.
type SupervisorChildSessions struct {
	mu      sync.RWMutex
	records map[string]*ChildRecord
	order   []string
	rlmChildSessionsExtra
	deleteNotifier     func(string)
	childUpdateSink    func(ChildRecord)
	lastNotifiedStatus map[string]string
}

func NewSupervisorChildSessions(link *SupervisorLink, agentDir, parentActiveSessionID, workerToken string) *SupervisorChildSessions {
	s := &SupervisorChildSessions{records: map[string]*ChildRecord{}, lastNotifiedStatus: map[string]string{}}
	s.rlmChildSessionsExtra.init()
	s.link, s.agentDir, s.parentActiveSessionID, s.workerToken = link, agentDir, parentActiveSessionID, workerToken
	return s
}
func (s *SupervisorChildSessions) Register(record ChildRecord) {
	s.mu.Lock()
	if _, ok := s.records[record.ChildID]; !ok {
		s.order = append(s.order, record.ChildID)
	}
	copy := record
	copy.ensureRLMState()
	s.records[record.ChildID] = &copy
	status := copy.State.Status()
	if s.lastNotifiedStatus == nil {
		s.lastNotifiedStatus = map[string]string{}
	}
	changed := s.lastNotifiedStatus[record.ChildID] != status
	s.lastNotifiedStatus[record.ChildID] = status
	sink := s.childUpdateSink
	s.mu.Unlock()
	if changed && sink != nil {
		sink(copy)
	}
}
func (s *SupervisorChildSessions) SetDeleteNotifier(notify func(string)) {
	s.mu.Lock()
	s.deleteNotifier = notify
	s.mu.Unlock()
}

func (s *SupervisorChildSessions) SetChildUpdateSink(sink func(ChildRecord)) {
	s.mu.Lock()
	s.childUpdateSink = sink
	s.mu.Unlock()
}
func (s *SupervisorChildSessions) Remove(childID string) bool {
	s.mu.RLock()
	record := s.records[childID]
	s.mu.RUnlock()
	return s.removeRecord(record, true)
}
func (s *SupervisorChildSessions) removeRecord(record *ChildRecord, notifyDelete bool) bool {
	if record == nil {
		return false
	}
	s.mu.Lock()
	if s.records[record.ChildID] != record {
		s.mu.Unlock()
		return false
	}
	delete(s.records, record.ChildID)
	delete(s.lastNotifiedStatus, record.ChildID)
	for i, id := range s.order {
		if id == record.ChildID {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	notify := s.deleteNotifier
	s.mu.Unlock()
	if notifyDelete && notify != nil {
		notify(record.ChildID)
	}
	return true
}

// finishRetirement completes a confirmed delete or close while its rename lock is held.
func (s *SupervisorChildSessions) finishRetirement(record *ChildRecord) {
	if record == nil || record.Retirement.Finished() {
		return
	}
	intent, confirmed := record.Retirement.Intent()
	if !confirmed {
		return
	}
	deleted := false
	switch intent.Kind {
	case "delete":
		deleted = true
	case "close":
	default:
		return
	}
	cancelledByDelete := deleted && intent.WasRunning
	if deleted {
		if intent.WasRunning {
			record.State.Apply(RunEvent{Kind: "delete_cancel"})
		}
		errorText := "Deleted by parent orchestrator"
		if stateError := record.State.Error(); stateError != nil {
			errorText = *stateError
		}
		s.RecordDeletedChild(deletedChild{
			rlmChildID:      RLMChildID(record.ChildID),
			activeSessionID: record.ActiveSessionID,
			sessionID:       record.SessionID,
			sessionName:     record.SessionName,
			sessionDir:      record.SessionDir,
			startedAtMS:     record.StartedAtMS,
			status:          record.State.Status(),
			answerPreview:   record.AnswerPreview,
			error:           errorText,
		})
	} else {
		record.noticeDelivered = true
	}
	if cancelledByDelete {
		s.recordChildCancelled(record, core.ChildCancelledParentDelete)
	}

	if deleted {
		var sink func(ChildRecord)
		var snapshot *ChildRecord
		s.mu.Lock()
		if record.Retirement.Apply(RetirementEvent{Kind: "claim", Step: FinishRosterEmitted}) {
			row := *record
			if !cancelledByDelete {
				row.State = ReseededRunState(DeletedByParentVerdict())
			}
			snapshot = &row
			sink = s.childUpdateSink
		}
		s.mu.Unlock()
		if sink != nil && snapshot != nil {
			sink(*snapshot)
		}
	}

	s.removeRecord(record, false)
	if deleted {
		s.mu.Lock()
		notify := s.deleteNotifier
		notified := record.Retirement.Apply(RetirementEvent{Kind: "claim", Step: FinishNotified})
		deliverNotice := cancelledByDelete && !record.noticeDelivered
		record.noticeDelivered = true
		s.mu.Unlock()
		if notified && notify != nil {
			notify(record.ChildID)
		}
		if deliverNotice {
			reason := "Deleted by parent orchestrator"
			notice := core.CreateRlmChildTerminalNotice(core.RlmChildTerminalNotice{
				Kind:        core.RlmChildCancelled,
				ChildID:     record.ChildID,
				SessionName: record.SessionName,
				Reason:      &reason,
			}, uint64(time.Now().UnixMilli()))
			s.deliverTerminalNotice(record, notice)
		}
	}

	s.RefreshRunning()
	record.State.Apply(RunEvent{Kind: "funnel"})
	finished := record.Retirement.Apply(RetirementEvent{Kind: "claim", Step: FinishFinished})
	s.NotifySettled()
	if deleted && finished {
		s.RunSettleHook()
	}
}

func (s *SupervisorChildSessions) Find(target string) *ChildRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if record := s.records[target]; record != nil {
		return record
	}
	for _, childID := range s.order {
		if record := s.records[childID]; childRecordMatches(record, target) {
			return record
		}
	}
	return nil
}

func (s *SupervisorChildSessions) findRecord(target string) *ChildRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, childID := range s.order {
		if record := s.records[childID]; childRecordMatches(record, target) {
			return record
		}
	}
	return nil
}

func unknownSession(err error) bool {
	for err != nil {
		if isUnknownActiveSession(err.Error()) {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func elapsedMS(nowMS, startedAtMS uint64) uint64 {
	if nowMS < startedAtMS {
		return 0
	}
	return nowMS - startedAtMS
}

// ledgerChildRecords rebuilds the current parent's records from live ledger edges.
func ledgerChildRecords(ledger *RLMChildLedger, parentFile string) []ChildRecord {
	if ledger == nil || !ledger.sessionsDirConfigured || parentFile == "" {
		return nil
	}
	edges, err := ledger.LiveEdgesOfParent(parentFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bh-daemon: RLM ledger reseed skipped: %v\n", err)
		return nil
	}
	records := make([]ChildRecord, 0, len(edges))
	for _, edge := range edges {
		childFile := edge.Child
		fileName := filepath.Base(childFile)
		sessionID := strings.TrimSuffix(fileName, filepath.Ext(fileName))
		var sessionIDValue *string
		if sessionID != "" {
			sessionIDValue = &sessionID
		}
		sessionDir := filepath.Dir(childFile)
		if sessionDir == "." {
			sessionDir = ""
		}
		display := ReadRLMSubagentDisplay(sessionDir)
		if display != nil && display.ChildID != edge.ChildID {
			display = nil
		}
		status := "done"
		if display != nil && display.Status == "running" {
			status = "error"
		}
		prompt := ""
		record := ChildRecord{
			ChildID: edge.ChildID, ActiveSessionID: sessionID, SessionID: sessionIDValue,
			SessionFile: &childFile, SessionName: edge.Name, SessionDir: sessionDir,
			State: ReseededRunState(RunVerdict{Kind: status}), Retirement: LiveRetirement(),
		}
		if display != nil {
			record.StartedAtMS = display.CreatedAt
			if display.Prompt != nil {
				prompt = *display.Prompt
			}
			var model map[string]json.RawMessage
			if json.Unmarshal(display.Model, &model) == nil {
				var provider, modelID string
				if json.Unmarshal(model["provider"], &provider) == nil && json.Unmarshal(model["modelId"], &modelID) == nil {
					record.Model = provider + "/" + modelID
				}
			}
		} else {
			record.StartedAtMS = fileCreationTimeMS(childFile)
		}
		record.Label = RLMChildLabel(prompt)
		record.noticeDelivered = true
		record.factory = edge.Factory != nil
		record.promptAdmitted = true
		record.usage = &ChildUsageRecord{ChildID: record.ChildID, primePending: true}
		record.ensureRLMState()
		records = append(records, record)
	}
	return records
}

// fileCreationTimeMS reads an OS-provided birth time, or returns zero when unavailable.
func fileCreationTimeMS(path string) uint64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	value := reflect.ValueOf(info.Sys())
	for value.IsValid() && value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return 0
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return 0
	}
	for _, name := range []string{"Birthtimespec", "Btim"} {
		field := value.FieldByName(name)
		if !field.IsValid() || field.Kind() != reflect.Struct {
			continue
		}
		sec := field.FieldByName("Sec")
		if !sec.IsValid() {
			sec = field.FieldByName("Tv_sec")
		}
		nsec := field.FieldByName("Nsec")
		if !nsec.IsValid() {
			nsec = field.FieldByName("Tv_nsec")
		}
		if sec.IsValid() && nsec.IsValid() && sec.CanInt() && nsec.CanInt() && sec.Int() >= 0 && nsec.Int() >= 0 {
			return uint64(sec.Int())*1_000 + uint64(nsec.Int())/1_000_000
		}
	}
	return 0
}
func (s *SupervisorChildSessions) List() []ChildRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]ChildRecord, 0, len(s.order))
	for _, id := range s.order {
		if record := s.records[id]; record != nil {
			rows = append(rows, *record)
		}
	}
	return rows
}

// Cancel asks the worker to stop and reports only a confirmed cancellation.
func (s *SupervisorChildSessions) Cancel(childID string) bool {
	s.mu.Lock()
	record := s.records[childID]
	if record == nil {
		s.mu.Unlock()
		return false
	}
	record.ensureRLMState()
	renameLock := record.renameLock
	s.mu.Unlock()
	if renameLock != nil {
		renameLock.Lock()
		defer renameLock.Unlock()
	}

	reason := "Cancelled by user"
	s.mu.Lock()
	if s.records[childID] != record || !record.State.IsRunning() {
		s.mu.Unlock()
		return false
	}
	noticeWasDelivered := record.noticeDelivered
	if !record.State.Apply(RunEvent{Kind: "cancel", Reason: &reason}) {
		s.mu.Unlock()
		return false
	}
	record.noticeDelivered = true
	activeSessionID := record.ActiveSessionID
	s.mu.Unlock()

	s.EmitChildUpdate(childID)
	s.emitChildUsage(record, false)
	payload, err := json.Marshal(map[string]any{"activeSessionId": activeSessionID})
	if err == nil {
		_, err = s.Command(DaemonCommand{Type: "abort", Payload: payload}, rlmHostKillTimeout)
	}
	confirmed := err == nil || strings.Contains(strings.ToLower(err.Error()), "unknown active session")
	if !confirmed {
		s.mu.Lock()
		record.State.Apply(RunEvent{Kind: "cancel_refused"})
		record.noticeDelivered = noticeWasDelivered
		s.mu.Unlock()
		s.EmitChildUpdate(childID)
		s.RefreshRunning()
		return false
	}

	s.recordChildCancelled(record, core.ChildCancelledUserCancel)
	s.NotifySettled()
	s.RefreshRunning()
	s.RunSettleHook()
	return true
}
