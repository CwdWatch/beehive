package core

import (
	"encoding/json"
	"fmt"
	agent "github.com/csmoke66/beehive/internal/agent"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const RequestPayloadCaptureKeep = 64
const RequestPayloadBudgetBytes = 64 * 1024 * 1024

var requestCaptureSequence atomic.Uint64

type RequestPayloadCapture struct {
	root, dir string
	keep      int
}

func NewRequestPayloadCapture(agentDir string) RequestPayloadCapture {
	return RequestPayloadCapture{root: agentDir, dir: filepath.Join(agentDir, "logs", "request-payloads"), keep: RequestPayloadCaptureKeep}
}
func RequestPayloadCaptureAtRooted(root, dir string, keep int) RequestPayloadCapture {
	return RequestPayloadCapture{root: root, dir: dir, keep: keep}
}
func (c RequestPayloadCapture) Record(payload any, model agent.Model, sessionID *string, requestSeq uint64) {
	if runtime.GOOS == "windows" {
		return
	}
	rel, e := filepath.Rel(c.root, c.dir)
	if e != nil || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return
	}
	cur := c.root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		cur = filepath.Join(cur, part)
		st, e := os.Lstat(cur)
		if e == nil && st.Mode()&os.ModeSymlink != 0 {
			return
		}
		if e != nil && !os.IsNotExist(e) {
			return
		}
	}
	if os.MkdirAll(c.dir, 0700) != nil {
		return
	}
	if os.Chmod(c.dir, 0700) != nil {
		return
	}
	envelope := map[string]any{"ts": time.Now().UTC().Format(time.RFC3339Nano), "model": model.ID, "requestSeq": requestSeq, "payload": payload}
	if sessionID != nil {
		envelope["sessionId"] = *sessionID
	}
	if model.Provider != "" {
		envelope["provider"] = model.Provider
	}
	if model.API != "" {
		envelope["api"] = model.API
	}
	if raw, err := json.Marshal(payload); err == nil {
		envelope["requestBytes"] = len(raw)
	}
	body, e := json.MarshalIndent(envelope, "", "  ")
	if e != nil {
		return
	}
	seq := requestCaptureSequence.Add(1)
	name := fmt.Sprintf("%d-%d-%08d.json", time.Now().UnixMilli(), os.Getpid(), seq)
	tmp := filepath.Join(c.dir, name+".tmp")
	target := filepath.Join(c.dir, name)
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	_, e = f.Write(body)
	if e == nil {
		e = f.Sync()
	}
	_ = f.Close()
	if e != nil {
		_ = os.Remove(tmp)
		return
	}
	if os.Rename(tmp, target) != nil {
		_ = os.Remove(tmp)
		return
	}
	c.prune()
}
func (c RequestPayloadCapture) prune() {
	entries, e := os.ReadDir(c.dir)
	if e != nil {
		return
	}
	names := []string{}
	for _, x := range entries {
		if !x.IsDir() {
			names = append(names, x.Name())
		}
	}
	sort.Strings(names)
	keep := c.keep
	if keep < 0 {
		keep = 0
	}
	for len(names) > keep {
		_ = os.Remove(filepath.Join(c.dir, names[0]))
		names = names[1:]
	}
}
