package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
)

func (s *AgentCronJobStore) sessionIDForArtifactPathLocked(path string) (string, bool) {
	for session, artifactPath := range s.artifactFiles {
		if filepath.Clean(artifactPath) == filepath.Clean(path) {
			return session, true
		}
	}
	return "", false
}

func (s *AgentCronJobStore) WriteJobsSessionArtifacts(jobs []AgentCronJob) error {
	previousHeartbeatSignature := heartbeatCatalogSignature(s.readJobs())
	s.mu.Lock()
	artifactFiles := make(map[string]string, len(s.artifactFiles))
	for session, path := range s.artifactFiles {
		artifactFiles[session] = path
	}
	defer func() {
		s.mu.Unlock()
		if heartbeatCatalogSignature(s.readJobs()) != previousHeartbeatSignature {
			s.notifyHeartbeatChange()
		}
	}()
	registered := make(map[string]struct{}, len(artifactFiles))
	paths := make([]string, 0, len(artifactFiles))
	for session, path := range artifactFiles {
		registered[session] = struct{}{}
		paths = append(paths, path)
	}
	for _, job := range jobs {
		if _, ok := registered[job.SessionID]; !ok {
			return fmt.Errorf("cron job session artifact not registered: %s", job.SessionID)
		}
	}
	d, err := s.databaseForPaths(paths)
	if err != nil {
		return err
	}
	if d == nil {
		return nil
	}
	err = d.Tx(context.Background(), func(tx *sql.Tx) error {
		currentBySession := make(map[string]CronJobsState, len(artifactFiles))
		for session := range artifactFiles {
			state, err := readCronDatabaseState(tx, session)
			if err != nil {
				return err
			}
			currentBySession[session] = state
		}
		incomingByID := make(map[string]AgentCronJob, len(jobs))
		for _, job := range jobs {
			incomingByID[job.ID] = job
		}
		mergedBySession := make(map[string][]AgentCronJob, len(artifactFiles))
		for session, current := range currentBySession {
			retained := make([]AgentCronJob, 0, len(current.Jobs))
			for _, job := range current.Jobs {
				incoming, exists := incomingByID[job.ID]
				if !exists || incoming.SessionID == session {
					retained = append(retained, job)
				}
			}
			sessionJobs := make([]AgentCronJob, 0)
			for _, job := range jobs {
				if job.SessionID == session {
					sessionJobs = append(sessionJobs, job)
				}
			}
			merged := MergeFreshJobs(retained, sessionJobs)
			if merged == nil {
				merged = []AgentCronJob{}
			}
			mergedBySession[session] = merged
		}
		sessionByJobID := make(map[string]string)
		for session, sessionJobs := range mergedBySession {
			for _, job := range sessionJobs {
				sessionByJobID[job.ID] = session
			}
		}
		allDispatches := make([]AgentCronDispatchRecord, 0)
		for _, state := range currentBySession {
			allDispatches = append(allDispatches, state.Dispatches...)
		}
		for session := range artifactFiles {
			current := currentBySession[session]
			if current.Jobs == nil {
				current.Jobs = []AgentCronJob{}
			}
			if current.Dispatches == nil {
				current.Dispatches = []AgentCronDispatchRecord{}
			}
			dispatches := make([]AgentCronDispatchRecord, 0)
			for _, dispatch := range allDispatches {
				if sessionByJobID[dispatch.JobID] == session {
					dispatches = append(dispatches, dispatch)
				}
			}
			next := CronJobsState{Jobs: mergedBySession[session], Dispatches: dispatches}
			before, err := json.Marshal(current)
			if err != nil {
				return err
			}
			after, err := json.Marshal(next)
			if err != nil {
				return err
			}
			if string(before) != string(after) {
				if err = writeCronDatabaseState(tx, session, next); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}
