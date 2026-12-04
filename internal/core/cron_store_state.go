package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

func IsoFromMillis(ms uint64) string { return time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339Nano) }
func ReadJobsState(path string) CronJobsState {
	b, e := os.ReadFile(path)
	if e != nil {
		return CronJobsState{}
	}
	var s CronJobsState
	if json.Unmarshal(b, &s) != nil {
		return CronJobsState{}
	}
	return s
}
func WriteJobsState(path string, state CronJobsState) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	b, e := json.Marshal(state)
	if e != nil {
		return e
	}
	tmp := path + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	return os.Rename(tmp, path)
}
func MergeFreshJobs(current, next []AgentCronJob) []AgentCronJob {
	byID := map[string]AgentCronJob{}
	for _, j := range current {
		byID[j.ID] = j
	}
	for _, j := range next {
		old, ok := byID[j.ID]
		if !ok || j.UpdatedAt >= old.UpdatedAt {
			byID[j.ID] = j
		}
	}
	out := make([]AgentCronJob, 0, len(byID))
	for _, j := range byID {
		out = append(out, j)
	}
	return out
}
