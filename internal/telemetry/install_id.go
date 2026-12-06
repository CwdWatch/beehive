package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/google/uuid"
)

const (
	stateFile    = "telemetry.json"
	stateVersion = 1
)

type installState struct {
	Version        uint64 `json:"version"`
	InstallationID string `json:"installationId"`
}

var installMu sync.Mutex

// ExistingInstallID reads a valid installation ID without creating state.
func ExistingInstallID(agentDir string) string {
	id, err := readInstallID(filepath.Join(agentDir, stateFile))
	if err != nil {
		return ""
	}
	return id
}

// InstallID loads or creates the installation ID. Concurrent callers converge
// on the ID published in telemetry.json; candidate writes are never exposed
// partially when hard links are supported.
func InstallID(agentDir string) (string, error) {
	installMu.Lock()
	defer installMu.Unlock()
	path := filepath.Join(agentDir, stateFile)
	if id, err := readInstallID(path); err != nil {
		return "", err
	} else if id != "" {
		return id, nil
	}
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return "", fmt.Errorf("create %s: %w", agentDir, err)
	}
	id := uuid.NewString()
	payload, err := json.MarshalIndent(installState{Version: stateVersion, InstallationID: id}, "", "  ")
	if err != nil {
		return "", err
	}
	won, err := publishExclusive(path, payload)
	if err != nil {
		return "", err
	}
	if !won {
		if existing, err := readInstallID(path); err != nil {
			return "", err
		} else if existing != "" {
			return existing, nil
		}
		if err := replaceInvalidState(path, payload); err != nil {
			return "", err
		}
	}
	if stored, err := readInstallID(path); err != nil {
		return "", err
	} else if stored != "" {
		return stored, nil
	}
	return id, nil
}

func readInstallID(path string) (string, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return "", nil
		}
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	b, err := io.ReadAll(f)
	closeErr := f.Close()
	if err != nil {
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
			return "", nil
		}
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if closeErr != nil {
		return "", fmt.Errorf("close %s: %w", path, closeErr)
	}
	// serde rejects duplicate known fields and matches field names exactly.
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(strings.NewReader(string(b)))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return "", nil
	}
	fields = make(map[string]json.RawMessage)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return "", nil
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return "", nil
		}
		name := key.(string)
		if name == "version" || name == "installationId" {
			if _, exists := fields[name]; exists {
				return "", nil
			}
			fields[name] = value
		}
	}
	if _, err := decoder.Token(); err != nil {
		return "", nil
	}
	var extra json.RawMessage
	if decoder.Decode(&extra) != io.EOF {
		return "", nil
	}
	var state installState
	version, hasVersion := fields["version"]
	id, hasID := fields["installationId"]
	if !hasVersion || !hasID || string(version) == "null" || string(id) == "null" ||
		json.Unmarshal(version, &state.Version) != nil || json.Unmarshal(id, &state.InstallationID) != nil ||
		state.Version != stateVersion || !validUUID(state.InstallationID) {
		return "", nil
	}
	return state.InstallationID, nil
}

func publishExclusive(path string, payload []byte) (bool, error) {
	tmp := uniqueSibling(path)
	err := createExclusive(tmp, payload)
	if err == nil {
		err = os.Link(tmp, path)
	}
	_ = os.Remove(tmp)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	// Hard links may be unsupported; exclusive create is the compatibility fallback.
	err = createExclusive(path, payload)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create %s: %w", path, err)
	}
	return true, nil
}

func replaceInvalidState(path string, payload []byte) error {
	tmp := uniqueSibling(path)
	if err := createExclusive(tmp, payload); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	if err := RenameOnto(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename %s -> %s: %w", tmp, path, err)
	}
	return nil
}

func uniqueSibling(path string) string { return path + "." + uuid.NewString() + ".tmp" }

func createExclusive(path string, payload []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(payload)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func validUUID(s string) bool {
	if len(s) != 36 || strings.Count(s, "-") != 4 {
		return false
	}
	parsed, err := uuid.Parse(s)
	if err != nil || parsed.String() != strings.ToLower(s) {
		return false
	}
	version := s[14]
	if version == '0' || version == '9' {
		return false
	}
	variant := s[19]
	return variant == '8' || variant == '9' || variant == 'a' || variant == 'b' || variant == 'A' || variant == 'B'
}
