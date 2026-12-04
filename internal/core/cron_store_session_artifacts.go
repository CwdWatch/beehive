package core

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func (s *AgentCronJobStore) WriteJobsSessionArtifacts(jobs []AgentCronJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range jobs {
		if _, ok := s.artifactFiles[j.SessionID]; !ok {
			return os.ErrNotExist
		}
	}
	for session, path := range s.artifactFiles {
		state := CronJobsState{}
		b, e := os.ReadFile(path)
		if e == nil {
			_ = json.Unmarshal(b, &state)
		} else if !os.IsNotExist(e) {
			return e
		}
		next := []AgentCronJob{}
		for _, j := range jobs {
			if j.SessionID == session {
				next = append(next, j)
			}
		}
		state.Jobs = next
		if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return e
		}
		raw, e := json.Marshal(state)
		if e != nil {
			return e
		}
		if e = os.WriteFile(path, raw, 0600); e != nil {
			return e
		}
	}
	return nil
}
