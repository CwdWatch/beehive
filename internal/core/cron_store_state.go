package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func IsoFromMillis(ms uint64) string {
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z")
}

func (s *AgentCronJobStore) statePathsLocked() []string {
	if !s.sessionArtifactMode {
		return []string{s.requireFilePath()}
	}
	paths := make([]string, 0, len(s.artifactFiles))
	for _, path := range s.artifactFiles {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func (s *AgentCronJobStore) requireFilePath() string {
	if s.sessionArtifactMode {
		panic("Cron job store requires a file path")
	}
	return s.FilePath
}

func hasRequiredJSONStringFields(fields map[string]json.RawMessage, keys ...string) bool {
	for _, key := range keys {
		raw, ok := fields[key]
		if !ok || string(bytes.TrimSpace(raw)) == "null" {
			return false
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
	}
	return true
}

func removeJSONFieldAliases(fields map[string]json.RawMessage, canonicalNames ...string) {
	for key := range fields {
		for _, canonical := range canonicalNames {
			if key != canonical && strings.EqualFold(key, canonical) {
				delete(fields, key)
				break
			}
		}
	}
}

func ReadJobsState(path string) CronJobsState {
	raw, err := os.ReadFile(path)
	if err != nil {
		return CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}
	}
	return decodeJobsState(raw)
}

func decodeJobsState(raw []byte) CronJobsState {
	empty := CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}
	if !utf8.Valid(raw) {
		return empty
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return empty
	}
	decode := func(key string, decodeOne func(json.RawMessage)) {
		var items []json.RawMessage
		if json.Unmarshal(fields[key], &items) != nil {
			return
		}
		for _, item := range items {
			decodeOne(item)
		}
	}
	state := empty
	decode("jobs", func(item json.RawMessage) {
		var object map[string]json.RawMessage
		if json.Unmarshal(item, &object) != nil {
			return
		}
		if !hasRequiredJSONStringFields(object, "id", "status", "activeSessionId", "sessionId", "sessionFile", "cwd", "prompt", "createdAt", "updatedAt") {
			return
		}
		// serde ignores noncanonical field names, while encoding/json matches them
		// case-insensitively, including on nested objects.
		removeJSONFieldAliases(object, "id", "status", "source", "runtimeKind", "deliveryMode", "activeSessionId", "sessionId", "sessionFile", "cwd", "label", "prompt", "schedule", "createdAt", "updatedAt", "nextRunAt", "lastRunAt", "lastSkippedAt", "lastError", "runCount")
		var schedule map[string]json.RawMessage
		if json.Unmarshal(object["schedule"], &schedule) != nil || !hasRequiredJSONStringFields(schedule, "kind", "expression") {
			return
		}
		removeJSONFieldAliases(schedule, "kind", "expression", "intervalMs")
		object["schedule"], _ = json.Marshal(schedule)
		canonicalItem, err := json.Marshal(object)
		if err != nil {
			return
		}
		var job AgentCronJob
		if json.Unmarshal(canonicalItem, &job) != nil {
			return
		}
		if rawMode, ok := object["deliveryMode"]; ok && string(bytes.TrimSpace(rawMode)) != "null" {
			var mode DeliveryMode
			if json.Unmarshal(rawMode, &mode) != nil || (mode != DeliveryModeSteer && mode != DeliveryModeFollowUp) {
				return
			}
		}
		switch job.Status {
		case JobStatusActive, JobStatusPaused, JobStatusCompleted, JobStatusCancelled:
		default:
			return
		}
		switch job.Schedule.Kind {
		case ScheduleKindOnce, ScheduleKindCron, ScheduleKindInterval:
		default:
			return
		}
		if rawRunCount, ok := object["runCount"]; ok {
			var runCount uint64
			if string(bytes.TrimSpace(rawRunCount)) == "null" || json.Unmarshal(rawRunCount, &runCount) != nil {
				return
			}
		}
		state.Jobs = append(state.Jobs, job)
	})
	decode("dispatches", func(item json.RawMessage) {
		var object map[string]json.RawMessage
		if json.Unmarshal(item, &object) != nil {
			return
		}
		if !hasRequiredJSONStringFields(object, "id", "jobId", "claimedAt", "scheduledFor") {
			return
		}
		removeJSONFieldAliases(object, "id", "jobId", "claimedAt", "scheduledFor")
		canonicalItem, err := json.Marshal(object)
		if err != nil {
			return
		}
		var dispatch AgentCronDispatchRecord
		if json.Unmarshal(canonicalItem, &dispatch) == nil {
			state.Dispatches = append(state.Dispatches, dispatch)
		}
	})
	return state
}
func writeJobsFile(path string, jobs []AgentCronJob) error {
	state, err := readCronState(path)
	if err != nil {
		return err
	}
	state.Jobs = mergeFreshCronJobs(state.Jobs, jobs)
	return WriteJobsState(path, state)
}

func WriteJobsState(path string, state CronJobsState) error {
	if state.Jobs == nil {
		state.Jobs = []AgentCronJob{}
	}
	if state.Dispatches == nil {
		state.Dispatches = []AgentCronDispatchRecord{}
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(state); err != nil {
		return err
	}
	// encoding/json escapes these separators even with HTML escaping disabled;
	// serde_json writes them as UTF-8. Skip escaped backslashes in string data.
	encoded := buffer.Bytes()
	var serialized bytes.Buffer
	for i := 0; i < len(encoded); i++ {
		if encoded[i] == '\\' && i+1 < len(encoded) {
			if encoded[i+1] == '\\' {
				serialized.Write(encoded[i : i+2])
				i++
				continue
			}
			if i+6 <= len(encoded) && (string(encoded[i:i+6]) == `\u2028` || string(encoded[i:i+6]) == `\u2029`) {
				serialized.Write([]byte{0xe2, 0x80, 0xa8 + encoded[i+5] - '8'})
				i += 5
				continue
			}
		}
		serialized.WriteByte(encoded[i])
	}
	if err := AtomicWrite(path, serialized.Bytes()); err != nil {
		return err
	}
	return SyncDirectory(filepath.Dir(path))
}
func MergeFreshJobs(current, next []AgentCronJob) []AgentCronJob {
	return mergeFreshCronJobs(current, next)
}
func isAtLeastAsFresh(candidate, current AgentCronJob) bool {
	currentTime, currentOK := parseISOMillis(current.UpdatedAt)
	if !currentOK {
		return true
	}
	candidateTime, candidateOK := parseISOMillis(candidate.UpdatedAt)
	return candidateOK && candidateTime >= currentTime
}
func resolveCronPath(path string) string {
	return filepath.Clean("/" + strings.TrimLeft(filepath.ToSlash(path), "/"))
}
