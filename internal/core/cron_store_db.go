package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "cron", Version: 1, SQL: `
CREATE TABLE cron_imported_files (
    path TEXT PRIMARY KEY
);
CREATE TABLE cron_jobs (
    session_id TEXT NOT NULL,
    id TEXT NOT NULL,
    position INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY (session_id, position)
);
CREATE INDEX cron_jobs_id ON cron_jobs(id);
CREATE TABLE cron_dispatches (
    session_id TEXT NOT NULL,
    id TEXT NOT NULL,
    job_id TEXT NOT NULL,
    position INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY (session_id, position)
);
CREATE INDEX cron_dispatches_id ON cron_dispatches(id);
`})
}

// NewAllSessionCronJobStore registers every session with persisted cron rows.
func NewAllSessionCronJobStore(home string) (*AgentCronJobStore, error) {
	d, err := db.OpenHome(home)
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT session_id FROM cron_jobs UNION SELECT session_id FROM cron_dispatches`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	store := NewSessionArtifactCronJobStore()
	for rows.Next() {
		var session string
		if err := rows.Scan(&session); err != nil {
			return nil, err
		}
		store.RegisterSessionArtifact(session, filepath.Join(home, "session-artifacts", session))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *AgentCronJobStore) databaseForPaths(paths []string) (*db.DB, error) {
	if !s.sessionArtifactMode {
		if s.FilePath == "" {
			return nil, nil
		}
		return db.OpenHome(filepath.Dir(s.FilePath))
	}
	if len(paths) == 0 {
		return nil, nil
	}
	path := filepath.Clean(paths[0])
	marker := string(filepath.Separator) + "session-artifacts" + string(filepath.Separator)
	if i := strings.Index(path, marker); i >= 0 {
		return db.OpenHome(path[:i])
	}
	return db.OpenHome(filepath.Dir(filepath.Dir(path)))
}

func (s *AgentCronJobStore) databaseSession(path string) string {
	if !s.sessionArtifactMode {
		return s.FilePath
	}
	id, _ := s.sessionIDForArtifactPathLocked(path)
	return id
}

func (s *AgentCronJobStore) databaseStates(paths []string) ([]CronJobsState, error) {
	d, err := s.databaseForPaths(paths)
	if err != nil || d == nil {
		return nil, err
	}
	states := make([]CronJobsState, 0, len(paths))
	err = d.Tx(context.Background(), func(tx *sql.Tx) error {
		for _, path := range paths {
			state, err := readCronDatabaseState(tx, s.databaseSession(path))
			if err != nil {
				return err
			}
			states = append(states, state)
		}
		return nil
	})
	return states, err
}

func readCronDatabaseState(tx *sql.Tx, sessionID string) (CronJobsState, error) {
	state := CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}
	rows, err := tx.Query(`SELECT payload FROM cron_jobs WHERE session_id = ? ORDER BY position, id`, sessionID)
	if err != nil {
		return state, err
	}
	for rows.Next() {
		var payload string
		var job AgentCronJob
		if err := rows.Scan(&payload); err != nil {
			rows.Close()
			return state, err
		}
		if err := json.Unmarshal([]byte(payload), &job); err != nil {
			rows.Close()
			return state, fmt.Errorf("decode cron job: %w", err)
		}
		state.Jobs = append(state.Jobs, job)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return state, err
	}
	if err := rows.Close(); err != nil {
		return state, err
	}
	rows, err = tx.Query(`SELECT payload FROM cron_dispatches WHERE session_id = ? ORDER BY position, id`, sessionID)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var payload string
		var dispatch AgentCronDispatchRecord
		if err := rows.Scan(&payload); err != nil {
			return state, err
		}
		if err := json.Unmarshal([]byte(payload), &dispatch); err != nil {
			return state, fmt.Errorf("decode cron dispatch: %w", err)
		}
		state.Dispatches = append(state.Dispatches, dispatch)
	}
	return state, rows.Err()
}

func writeCronDatabaseState(tx *sql.Tx, sessionID string, state CronJobsState) error {
	if _, err := tx.Exec(`DELETE FROM cron_jobs WHERE session_id = ?`, sessionID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM cron_dispatches WHERE session_id = ?`, sessionID); err != nil {
		return err
	}
	for i, job := range state.Jobs {
		payload, err := json.Marshal(job)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO cron_jobs(session_id, id, position, payload) VALUES (?, ?, ?, ?)`, sessionID, job.ID, i, string(payload)); err != nil {
			return err
		}
	}
	for i, dispatch := range state.Dispatches {
		payload, err := json.Marshal(dispatch)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO cron_dispatches(session_id, id, job_id, position, payload) VALUES (?, ?, ?, ?, ?)`, sessionID, dispatch.ID, dispatch.JobID, i, string(payload)); err != nil {
			return err
		}
	}
	return nil
}
