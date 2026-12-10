package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

// AtomicWrite replaces a file using a private temporary file, sync and rename.
func AtomicWrite(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp%d", path, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *SessionManager) persistEntry(index int) error {
	if !m.persist || m.sessionFile == nil {
		return nil
	}
	entry := m.fileEntries[index]
	stateOrInfo := entry.Type == "session_state" || entry.Type == "session_info"
	if !m.hasAssistantEntry && !stateOrInfo {
		m.flushed = false
		return nil
	}
	if m.window == nil && !m.flushed {
		if err := m.tryRewriteFile(); err != nil {
			return err
		}
		m.flushed = true
		return nil
	}
	store, err := DefaultTranscripts()
	if err != nil {
		return err
	}
	return store.Append(context.Background(), m.sessionID, serializeSessionEntry(entry))
}

func (m *SessionManager) tryRewriteFile() error {
	if m.window != nil {
		return errors.New("hydrate full session history before rewriting")
	}
	if m.sessionFile == nil || !m.persist || len(m.fileEntries) == 0 {
		return nil
	}
	store, err := DefaultTranscripts()
	if err != nil {
		return err
	}
	lines := make([]string, 0, len(m.fileEntries)-1)
	for _, entry := range m.fileEntries[1:] {
		lines = append(lines, serializeSessionEntry(entry))
	}
	return store.Replace(context.Background(), m.sessionID, serializeSessionEntry(m.fileEntries[0]), lines)
}

func (m *SessionManager) rewriteFile() {
	if err := m.tryRewriteFile(); err != nil {
		slog.Error("session rewrite failed", "error", err)
	}
}

func (m *SessionManager) buildIndex() {
	m.byID = make(map[string]int)
	m.labelsByID = make(map[string]string)
	m.labelTimestampsByID = make(map[string]string)
	m.leafID = nil
	for index, entry := range m.fileEntries {
		if entry.Type == "session" {
			continue
		}
		if id := entry.EntryID(); id != nil {
			m.byID[*id] = index
			m.setLeafID(id)
		}
		if entry.Type == "label" {
			target := rawString(entry.Fields.Values, "targetId")
			rawLabel, hasLabel := entry.Fields.Values["label"]
			var label *string
			if hasLabel && string(rawLabel) != "null" {
				var value string
				if json.Unmarshal(rawLabel, &value) == nil {
					label = &value
				}
			}
			if label != nil {
				m.labelsByID[target] = *label
				m.labelTimestampsByID[target] = entry.Timestamp
			} else {
				delete(m.labelsByID, target)
				delete(m.labelTimestampsByID, target)
			}
		}
	}
}

func (m *SessionManager) refreshHasAssistantEntry(entries []types.FileEntry) {
	m.hasAssistantEntry = false
	for _, entry := range entries {
		if entry.Type == "message" && entryRole(entry) == "assistant" {
			m.hasAssistantEntry = true
			return
		}
	}
}

func (m *SessionManager) flushNow() error {
	if !m.persist || m.sessionFile == nil {
		return nil
	}
	if m.flushed {
		return nil
	}
	if err := m.tryRewriteFile(); err != nil {
		return err
	}
	m.flushed = true
	return nil
}

func (m *SessionManager) IsPersisted() bool { return m.persist }

func (m *SessionManager) OnBilledRow(sink BilledRowSink) { m.billedRowSink = sink }
func (m *SessionManager) onBilledRow(sink BilledRowSink) { m.OnBilledRow(sink) }

func nonemptyLineCount(data []byte) int {
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}
