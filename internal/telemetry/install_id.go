package telemetry

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

const stateFile = "telemetry.json"

type installState struct {
	Version        uint64 `json:"version"`
	InstallationID string `json:"installationId"`
}

var installMu sync.Mutex

func ExistingInstallID(agentDir string) string {
	b, e := os.ReadFile(filepath.Join(agentDir, stateFile))
	if e != nil {
		return ""
	}
	var s installState
	if json.Unmarshal(b, &s) != nil || s.Version != 1 || !validUUID(s.InstallationID) {
		return ""
	}
	return s.InstallationID
}
func InstallID(agentDir string) (string, error) {
	installMu.Lock()
	defer installMu.Unlock()
	if id := ExistingInstallID(agentDir); id != "" {
		return id, nil
	}
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	x := hex.EncodeToString(b)
	id := x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]
	payload, err := json.MarshalIndent(installState{1, id}, "", "  ")
	if err != nil {
		return "", err
	}
	payload = append(payload, '\n')
	f, err := os.CreateTemp(agentDir, ".telemetry-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(payload)
	}
	if err == nil {
		err = f.Close()
	} else {
		f.Close()
	}
	if err != nil {
		return "", err
	}
	if err = os.Rename(tmp, filepath.Join(agentDir, stateFile)); err != nil {
		return "", err
	}
	return id, nil
}
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
