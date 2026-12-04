package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const RequestTimingEnv = "BEEHIVE_REQUEST_TIMING"
const requestTimingMaxBytes int64 = 20 * 1024 * 1024

func RequestTimingEnabled(settings bool) bool {
	v := strings.ToLower(os.Getenv(RequestTimingEnv))
	return settings || v == "1" || v == "true" || v == "yes"
}

type RequestTimingLog struct {
	Path     string
	MaxBytes int64
}

func NewRequestTimingLog(agentDir string) RequestTimingLog {
	return RequestTimingLog{Path: filepath.Join(agentDir, "logs", "agent.jsonl"), MaxBytes: requestTimingMaxBytes}
}
func (l RequestTimingLog) Info(message string, fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	fields["level"] = "info"
	fields["component"] = "coding-agent.request-timing"
	fields["msg"] = message
	fields["pid"] = os.Getpid()
	b, e := json.Marshal(fields)
	if e != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(l.Path), 0700)
	if st, e := os.Stat(l.Path); e == nil && st.Size() > l.MaxBytes {
		old := strings.TrimSuffix(l.Path, filepath.Ext(l.Path)) + ".jsonl.old"
		_ = os.Remove(old)
		_ = os.Rename(l.Path, old)
	}
	f, e := os.OpenFile(l.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}
