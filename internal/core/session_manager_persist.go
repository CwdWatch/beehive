package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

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

// BackupSessionFile saves an existing transcript before a rewrite.
func BackupSessionFile(path string) error {
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	backup := fmt.Sprintf("%s.pre-rewrite-%d", path, time.Now().UnixMilli())
	target, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	if err == nil {
		err = target.Chmod(info.Mode().Perm())
	}
	return errors.Join(err, target.Close())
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
	_, statErr := os.Stat(*m.sessionFile)
	fileExists := statErr == nil
	if m.window == nil && (!m.flushed || !fileExists) {
		if err := m.tryRewriteFile(); err != nil {
			return err
		}
		m.flushed = true
		return nil
	}
	line := append([]byte(serializeSessionEntry(entry)), '\n')
	return AppendCached(*m.sessionFile, line, m.appendOwnership)
}

func (m *SessionManager) tryRewriteFile() error {
	if m.window != nil {
		return errors.New("hydrate full session history before rewriting")
	}
	if m.sessionFile == nil || !m.persist {
		return nil
	}
	var b strings.Builder
	for i, entry := range m.fileEntries {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(serializeSessionEntry(entry))
	}
	b.WriteByte('\n')
	if data, err := os.ReadFile(*m.sessionFile); err == nil && nonemptyLineCount(data) > len(m.fileEntries) {
		if err = BackupSessionFile(*m.sessionFile); err != nil {
			return err
		}
	}
	return AtomicWrite(*m.sessionFile, []byte(b.String()))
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
		if _, err := os.Stat(*m.sessionFile); err == nil {
			return nil
		}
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
