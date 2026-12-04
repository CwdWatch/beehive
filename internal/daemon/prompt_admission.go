package daemon

import (
	"crypto/rand"
	"encoding/hex"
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
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return fmt.Errorf("generate admission id: %w", err)
	}
	t.admissions[key] = PromptAdmission{WorkerAdmissionID: "supervisor-admission:" + hex.EncodeToString(nonce[:]), Status: AdmissionWaiting}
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
func (t *PromptAdmissionTable) Rekey(from, to string) bool {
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
