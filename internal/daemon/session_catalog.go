package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// catalogSessionMatch resolves an id prefix or exact session name. Multiple
// matches are errors rather than an arbitrary choice.
func catalogSessionMatch(sessions []SessionInfo, selector string) (*SessionInfo, error) {
	var found *SessionInfo
	for i := range sessions {
		info := &sessions[i]
		if strings.HasPrefix(info.ID, selector) || (info.Name != nil && *info.Name == selector) {
			if found != nil {
				return nil, fmt.Errorf("Ambiguous session selector %q", selector)
			}
			found = info
		}
	}
	return found, nil
}

// resolveSavedSession searches cwd-local sessions before the global catalog,
// then restores a matching archived session without replacing a live file.
func resolveSavedSession(sessionsDir, archiveDir, selector, cwd string) (*SessionInfo, error) {
	all := listSessions(sessionsDir)
	local := make([]SessionInfo, 0, len(all))
	for _, info := range all {
		if info.Cwd == cwd {
			local = append(local, info)
		}
	}
	match, err := catalogSessionMatch(local, selector)
	if err != nil {
		return nil, err
	}
	if match != nil {
		return match, nil
	}
	match, err = catalogSessionMatch(all, selector)
	if err != nil || match != nil {
		return match, err
	}
	archived := listSessions(archiveDir)
	local = local[:0]
	for _, info := range archived {
		if info.Cwd == cwd {
			local = append(local, info)
		}
	}
	match, err = catalogSessionMatch(local, selector)
	if err != nil {
		return nil, err
	}
	if match == nil {
		match, err = catalogSessionMatch(archived, selector)
	}
	if err != nil || match == nil {
		return match, err
	}
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		return nil, fmt.Errorf("create sessions directory: %w", err)
	}
	destination := filepath.Join(sessionsDir, sessionFileName(match.ID))
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("create restore staging name: %w", err)
	}
	temp := filepath.Join(sessionsDir, ".restore-"+hex.EncodeToString(nonce[:])+".tmp")
	source, err := os.Open(match.Path)
	if err != nil {
		return nil, fmt.Errorf("restore archived session %s: %w", match.ID, err)
	}
	defer source.Close()
	staging, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, fmt.Errorf("stage archived session: %w", err)
	}
	_, copyErr := io.Copy(staging, source)
	stat, statErr := source.Stat()
	if copyErr == nil && statErr == nil {
		statErr = os.Chtimes(temp, stat.ModTime(), stat.ModTime())
	}
	if copyErr == nil {
		copyErr = statErr
	}
	if copyErr == nil {
		copyErr = staging.Sync()
	}
	closeErr := staging.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr == nil {
		copyErr = os.Link(temp, destination)
	}
	removeErr := os.Remove(temp)
	if copyErr != nil {
		return nil, fmt.Errorf("publish restored session: %w", copyErr)
	}
	if removeErr != nil {
		return nil, fmt.Errorf("remove restore staging file: %w", removeErr)
	}
	if err := os.Remove(match.Path); err != nil {
		return nil, fmt.Errorf("unlink restored archive: %w", err)
	}
	match.Path = destination
	return match, nil
}
