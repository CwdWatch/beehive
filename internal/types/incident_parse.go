package types

import (
	"encoding/json"
	"strconv"
	"strings"
)

func TimestampToMs(s string) *int64 {
	s = strings.TrimSpace(s)
	m := incidentTimestampPattern.FindStringSubmatch(s)
	if len(m) == 0 {
		return nil
	}
	year, _ := strconv.ParseInt(m[1], 10, 64)
	month, _ := strconv.ParseUint(m[2], 10, 32)
	day, _ := strconv.ParseUint(m[3], 10, 32)
	y, mo, d := year, uint32(month), uint32(day)
	days, ok := DaysFromCivil(y, mo, d)
	if !ok {
		return nil
	}
	ry, rm, rd := CivilFromDays(days)
	if ry != y || rm != mo || rd != d {
		return nil
	}
	hour, min, sec := int64(0), int64(0), int64(0)
	ms := int64(0)
	zone := int64(0)
	if m[4] != "" {
		hour, _ = strconv.ParseInt(m[4], 10, 64)
		min, _ = strconv.ParseInt(m[5], 10, 64)
		if m[6] != "" {
			sec, _ = strconv.ParseInt(m[6], 10, 64)
		}
		if m[7] != "" {
			frac := m[7]
			if len(frac) > 3 {
				frac = frac[:3]
			}
			for len(frac) < 3 {
				frac += "0"
			}
			ms, _ = strconv.ParseInt(frac, 10, 64)
		}
		if hour > 23 || min > 59 || sec > 59 {
			return nil
		}
		if m[8] != "" && m[8] != "Z" {
			z := strings.ReplaceAll(m[8], ":", "")
			sign := int64(1)
			if z[0] == '-' {
				sign = -1
			}
			zh, _ := strconv.ParseInt(z[1:3], 10, 64)
			zm := int64(0)
			if len(z) > 3 {
				zm, _ = strconv.ParseInt(z[3:5], 10, 64)
			}
			if zh > 23 || zm > 59 {
				return nil
			}
			zone = sign * (zh*3600000 + zm*60000)
		}
	}
	v := days*86400000 + hour*3600000 + min*60000 + sec*1000 + ms - zone
	return &v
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
