package core

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "cron", Version: 1, SQL: `
CREATE TABLE cron_jobs (
    session_id TEXT NOT NULL,
    id TEXT NOT NULL,
    position INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY (session_id, id)
);
CREATE TABLE cron_dispatches (
    session_id TEXT NOT NULL,
    id TEXT NOT NULL,
    job_id TEXT NOT NULL,
    position INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY (session_id, id)
);
`})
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
