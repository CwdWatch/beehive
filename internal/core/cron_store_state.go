package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func IsoFromMillis(ms uint64) string { return time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339Nano) }
func ReadJobsState(path string) CronJobsState {
	empty := CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}
	raw, err := os.ReadFile(path)
	if err != nil {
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
		for _, key := range []string{"id", "status", "activeSessionId", "sessionId", "sessionFile", "cwd", "prompt", "schedule", "createdAt", "updatedAt"} {
			if _, ok := object[key]; !ok {
				return
			}
		}
		var job AgentCronJob
		if json.Unmarshal(item, &job) != nil {
			return
		}
		if rawMode, ok := object["deliveryMode"]; ok && string(rawMode) != "null" {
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
		var schedule map[string]json.RawMessage
		if json.Unmarshal(object["schedule"], &schedule) != nil {
			return
		}
		if _, ok := schedule["kind"]; !ok {
			return
		}
		if _, ok := schedule["expression"]; !ok {
			return
		}
		switch job.Schedule.Kind {
		case ScheduleKindOnce, ScheduleKindCron, ScheduleKindInterval:
		default:
			return
		}
		state.Jobs = append(state.Jobs, job)
	})
	decode("dispatches", func(item json.RawMessage) {
		var object map[string]json.RawMessage
		if json.Unmarshal(item, &object) != nil {
			return
		}
		for _, key := range []string{"id", "jobId", "claimedAt", "scheduledFor"} {
			if _, ok := object[key]; !ok {
				return
			}
		}
		var dispatch AgentCronDispatchRecord
		if json.Unmarshal(item, &dispatch) == nil {
			state.Dispatches = append(state.Dispatches, dispatch)
		}
	})
	return state
}
func WriteJobsState(path string, state CronJobsState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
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
	raw := buffer.Bytes()
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func MergeFreshJobs(current, next []AgentCronJob) []AgentCronJob {
	out := append([]AgentCronJob(nil), current...)
	indices := make(map[string]int, len(out))
	for i, job := range out {
		indices[job.ID] = i
	}
	for _, job := range next {
		if i, ok := indices[job.ID]; ok {
			if isAtLeastAsFresh(job, out[i]) {
				out[i] = job
			}
			continue
		}
		indices[job.ID] = len(out)
		out = append(out, job)
	}
	return out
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
