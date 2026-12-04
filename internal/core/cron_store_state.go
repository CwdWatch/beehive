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
	b, e := json.MarshalIndent(state, "", "  ")
	if e != nil {
		return e
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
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
		if i, exists := indices[job.ID]; exists {
			if job.UpdatedAt >= out[i].UpdatedAt {
				out[i] = job
			}
			continue
		}
		indices[job.ID] = len(out)
		out = append(out, job)
	}
	return out
}
