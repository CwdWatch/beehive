package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/csmoke66/beehive/internal/types"
)

func writeWindowStats(tx *sql.Tx, sessionID string, through int64, snapshot windowSnapshot) error {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO session_window_stats(session_id, through_seq, stats) VALUES (?, ?, ?) ON CONFLICT(session_id) DO UPDATE SET through_seq=excluded.through_seq, stats=excluded.stats`, sessionID, through, string(data))
	return err
}

func readWindowStats(t *Transcripts, tx *sql.Tx, sessionID string) (*WindowedSessionStore, bool, error) {
	var through int64
	var raw string
	err := tx.QueryRow(`SELECT through_seq, stats FROM session_window_stats WHERE session_id = ?`, sessionID).Scan(&through, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var snapshot windowSnapshot
	if json.Unmarshal([]byte(raw), &snapshot) != nil || snapshot.Version != windowSnapshotVersion || snapshot.Start == 0 {
		return nil, false, nil
	}
	rows, err := tx.QueryContext(context.Background(), `SELECT seq, line FROM session_entries WHERE session_id = ? AND seq >= ? ORDER BY seq`, sessionID, snapshot.Start)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var entries []types.FileEntry
	var lines []string
	var last int64
	var newIDs []string
	for rows.Next() {
		var seq int64
		var line string
		if err := rows.Scan(&seq, &line); err != nil {
			return nil, false, err
		}
		var e types.FileEntry
		if json.Unmarshal([]byte(line), &e) != nil {
			return nil, false, nil
		}
		if seq > through {
			// Work clocks are opaque to FileEntry but do not change window summaries.
			// A null timestamp is rejected by the cold window reader as well.
			workClock := e.Type == "session_work_clock" && !bytes.Equal(bytes.TrimSpace(e.Fields.Values["timestamp"]), []byte("null"))
			if (e.Unknown && !workClock) || e.ID == "" || e.ParentID == nil || *e.ParentID != snapshot.Leaf || e.Type == "compaction" || e.Type == "child_usage_attributed" {
				return nil, false, nil
			}
			snapshot.Leaf = e.ID
			updateWindowSnapshot(&snapshot, e)
			newIDs = append(newIDs, e.ID)
		}
		entries = append(entries, e)
		lines = append(lines, line)
		last = seq
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}
	if last < through || len(entries) == 0 || entries[len(entries)-1].ID != snapshot.Leaf {
		return nil, false, nil
	}
	for _, id := range newIDs {
		var count int
		if err := tx.QueryRow(`SELECT count(*) FROM session_entries WHERE session_id = ? AND entry_id = ?`, sessionID, id).Scan(&count); err != nil {
			return nil, false, err
		}
		if count != 1 {
			return nil, false, nil
		}
	}
	var header types.FileEntry
	if json.Unmarshal([]byte(snapshot.Header), &header) != nil {
		return nil, false, nil
	}
	entries = append([]types.FileEntry{header}, entries...)
	applyWindowAttributions(entries, snapshot.Metadata)
	applyChildUsageAttributions(entries)
	if last > through {
		if err := writeWindowStats(tx, sessionID, last, snapshot); err != nil {
			return nil, false, err
		}
	}
	return &WindowedSessionStore{path: sessionID, transcripts: t, entries: entries, rawEntries: lines, metadataEntries: snapshot.Metadata, messageCount: snapshot.MessageCount, olderPathStats: snapshot.Stats, firstUserMessage: snapshot.FirstUser, leafID: snapshot.Leaf, settings: SessionContext{ThinkingLevel: snapshot.Thinking, ServiceTier: snapshot.Tier, Model: snapshot.Model}, boundaryModel: snapshot.BoundaryModel, retainedWholeFile: snapshot.RetainedWholeFile, snapshot: snapshot, reads: WindowReadStats{CacheHit: true}}, true, nil
}
