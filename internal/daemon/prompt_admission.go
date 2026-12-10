package daemon

import (
	"fmt"
	"strings"
	"sync"
)

type AdmissionStatus uint8

const (
	AdmissionWaiting AdmissionStatus = iota
	AdmissionOwned
	AdmissionCancelled
)

type PromptAdmission struct {
	WorkerAdmissionID               string
	Status                          AdmissionStatus
	WorkerID, WorkerActiveSessionID string
}
type PromptAdmissionTable struct {
	mu         sync.Mutex
	admissions map[string]PromptAdmission
}

func promptAdmissionKey(session, id string) string { return session + "\x00" + id }
func (t *PromptAdmissionTable) Register(session, id string) error {
	if id == "" {
		return fmt.Errorf("admissionId must not be empty")
	}
	if strings.ContainsRune(id, 0) {
		return fmt.Errorf("admissionId must not contain NUL")
	}
	if session == "" {
		return fmt.Errorf("Prompt admission requires string activeSessionId and admissionId")
	}
	if strings.ContainsRune(session, 0) {
		return fmt.Errorf("activeSessionId must not contain NUL")
	}
	key := promptAdmissionKey(session, id)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.admissions == nil {
		t.admissions = make(map[string]PromptAdmission)
	}
	if _, ok := t.admissions[key]; ok {
		return fmt.Errorf("Prompt admission id is already in use: %s", id)
	}
	t.admissions[key] = PromptAdmission{WorkerAdmissionID: "supervisor-admission:" + id, Status: AdmissionWaiting}
	return nil
}
func (t *PromptAdmissionTable) CancelAllWaiting() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for key, record := range t.admissions {
		if record.Status == AdmissionWaiting {
			record.Status = AdmissionCancelled
			t.admissions[key] = record
		}
	}
}
func (t *PromptAdmissionTable) with(key string, f func(PromptAdmission) any) (any, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	row, ok := t.admissions[key]
	if !ok {
		return nil, false
	}
	return f(row), true
}

func (t *PromptAdmissionTable) update(key string, f func(*PromptAdmission)) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	row, ok := t.admissions[key]
	if !ok {
		return false
	}
	f(&row)
	t.admissions[key] = row
	return true
}

func (t *PromptAdmissionTable) updateResolvedWorker(key, workerID string) (cancelled bool) {
	t.update(key, func(current *PromptAdmission) {
		if current.Status == AdmissionCancelled {
			cancelled = true
			return
		}
		current.WorkerID = workerID
		current.WorkerActiveSessionID = workerID
	})
	return cancelled
}

func (t *PromptAdmissionTable) Rekey(from, to string) bool {
	if from == to {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	row, ok := t.admissions[from]
	if !ok {
		return false
	}
	if _, exists := t.admissions[to]; exists {
		return false
	}
	delete(t.admissions, from)
	t.admissions[to] = row
	return true
}

func (t *PromptAdmissionTable) SoleKeyForAdmissionID(id string) (string, bool) {
	if id == "" {
		return "", false
	}
	suffix := "\x00" + id
	t.mu.Lock()
	defer t.mu.Unlock()
	key := ""
	for candidate := range t.admissions {
		if strings.HasSuffix(candidate, suffix) {
			if key != "" {
				return "", false
			}
			key = candidate
		}
	}
	return key, key != ""
}
func (t *PromptAdmissionTable) Remove(session, id string) {
	t.mu.Lock()
	delete(t.admissions, promptAdmissionKey(session, id))
	t.mu.Unlock()
}
func (t *PromptAdmissionTable) Status(session, id string) (PromptAdmission, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.admissions[promptAdmissionKey(session, id)]
	return v, ok
}

// WorkerAdmissions tracks whether an admitted worker prompt is waiting, owned, or cancelled.
type WorkerAdmissions struct {
	mu         sync.Mutex
	admissions map[string]AdmissionStatus
}

func (a *WorkerAdmissions) register(id string) {
	a.mu.Lock()
	if a.admissions == nil {
		a.admissions = make(map[string]AdmissionStatus)
	}
	a.admissions[id] = AdmissionWaiting
	a.mu.Unlock()
}

func (a *WorkerAdmissions) commit(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch a.admissions[id] {
	case AdmissionWaiting:
		a.admissions[id] = AdmissionOwned
		return true
	case AdmissionOwned:
		return true
	default:
		return false
	}
}

func (a *WorkerAdmissions) clear(id string) {
	a.mu.Lock()
	delete(a.admissions, id)
	a.mu.Unlock()
}

func (a *WorkerAdmissions) status(id string) (AdmissionStatus, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	status, ok := a.admissions[id]
	return status, ok
}

func (a *WorkerAdmissions) cancel(id string) (AdmissionStatus, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	status, ok := a.admissions[id]
	if !ok {
		return 0, false
	}
	if status == AdmissionWaiting {
		status = AdmissionCancelled
		a.admissions[id] = status
	}
	return status, true
}
