package types

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func TimestampToMs(s string) *int64 {
	s = strings.TrimSpace(s)
	layouts := []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02T15:04-0700", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05", "2006-01-02"}
	for _, l := range layouts {
		if t, e := time.Parse(l, s); e == nil {
			v := t.UnixMilli()
			return &v
		}
	}
	return nil
}
func ParseIncidentLogLine(line string) *IncidentLogEntry {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &m) != nil {
		return nil
	}
	var ts, msg, level, component, socket string
	_ = json.Unmarshal(m["ts"], &ts)
	_ = json.Unmarshal(m["msg"], &msg)
	if ts == "" || msg == "" {
		return nil
	}
	ms := TimestampToMs(ts)
	if ms == nil {
		return nil
	}
	_ = json.Unmarshal(m["level"], &level)
	_ = json.Unmarshal(m["component"], &component)
	_ = json.Unmarshal(m["socketPath"], &socket)
	if level == "" {
		level = "warn"
	}
	if component == "" {
		component = "unknown"
	}
	var pid *int64
	if v := m["pid"]; len(v) > 0 {
		var n json.Number
		d := json.NewDecoder(strings.NewReader(string(v)))
		d.UseNumber()
		var x any
		if d.Decode(&x) == nil {
			if n, ok := x.(json.Number); ok {
				i, e := strconv.ParseInt(n.String(), 10, 64)
				if e == nil {
					pid = &i
				}
			}
		}
	}
	fields := NewOrderedObject()
	for k, v := range m {
		fields.Set(k, v)
	}
	var sp *string
	if socket != "" {
		sp = &socket
	}
	return &IncidentLogEntry{*ms, level, component, msg, sp, pid, fields}
}
func ParseIncidentDaemonLogLine(line string) *IncidentLogEntry {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "[") {
		return nil
	}
	i := strings.Index(line, "]")
	if i < 0 {
		return nil
	}
	ts, rest := line[1:i], strings.TrimSpace(line[i+1:])
	if rest == "" {
		return nil
	}
	ms := TimestampToMs(ts)
	if ms == nil {
		return nil
	}
	component := "coding-agent.daemon"
	msg := rest
	if strings.HasPrefix(rest, "supervisor:") {
		component = "coding-agent.daemon-supervisor"
		msg = strings.TrimSpace(strings.TrimPrefix(rest, "supervisor:"))
	}
	if msg == "" {
		return nil
	}
	return &IncidentLogEntry{TimeMs: *ms, Level: "warn", Component: component, Msg: msg, Fields: NewOrderedObject()}
}

var _ = fmt.Sprintf
