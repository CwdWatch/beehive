package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

type infoUsageRow struct {
	ID    string `json:"id"`
	Usage Usage  `json:"usage"`
}
type infoSnapshot struct {
	Info               SessionInfo         `json:"info"`
	LastActivity       uint64              `json:"lastActivity"`
	UsageRows          []infoUsageRow      `json:"usageRows"`
	UsageIndex         map[string]int      `json:"usageIndex"`
	AttributedIDs      map[string]struct{} `json:"attributedIds"`
	Attributed, Billed Usage
}

func snapshotInfo(a sessionInfoAccumulator) infoSnapshot {
	rows := make([]infoUsageRow, len(a.usageRows))
	for i, row := range a.usageRows {
		rows[i] = infoUsageRow{row.id, row.usage}
	}
	return infoSnapshot{Info: a.info, LastActivity: a.lastActivity, UsageRows: rows, UsageIndex: a.usageIndex, AttributedIDs: a.attributedIDs, Attributed: a.attributed, Billed: a.billed}
}
func (s infoSnapshot) accumulator() sessionInfoAccumulator {
	rows := make([]sessionUsageRow, len(s.UsageRows))
	for i, row := range s.UsageRows {
		rows[i] = sessionUsageRow{id: row.ID, usage: row.Usage}
	}
	return sessionInfoAccumulator{info: s.Info, lastActivity: s.LastActivity, usageRows: rows, usageIndex: s.UsageIndex, attributedIDs: s.AttributedIDs, attributed: s.Attributed, billed: s.Billed}
}

// PrecomputeInfo returns the current folded roster metadata, updating its database cache.
func PrecomputeInfo(t *core.Transcripts, ref string) (SessionInfo, error) {
	ctx := context.Background()
	id := core.SessionIDFromRef(ref)
	d := t.Database()
	var summary string
	var through, latest int64
	err := d.QueryRowContext(ctx, `SELECT c.summary, c.through_seq, COALESCE((SELECT MAX(seq) FROM session_entries WHERE session_id=s.id),0) FROM sessions s JOIN session_info_stats c ON c.session_id=s.id WHERE s.id=?`, id).Scan(&summary, &through, &latest)
	if err == nil && through == latest && summary != "" {
		var info SessionInfo
		if err := json.Unmarshal([]byte(summary), &info); err != nil {
			return SessionInfo{}, err
		}
		return info, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SessionInfo{}, err
	}
	var result SessionInfo
	err = d.Tx(ctx, func(tx *sql.Tx) error { return foldInfoTx(ctx, tx, id, &result) })
	return result, err
}

func foldInfoTx(ctx context.Context, tx *sql.Tx, id string, result *SessionInfo) error {
	var header string
	if err := tx.QueryRowContext(ctx, `SELECT header FROM sessions WHERE id=?`, id).Scan(&header); err != nil {
		return err
	}
	var raw string
	var seq int64
	err := tx.QueryRowContext(ctx, `SELECT info, through_seq FROM session_info_stats WHERE session_id=?`, id).Scan(&raw, &seq)
	var acc sessionInfoAccumulator
	if errors.Is(err, sql.ErrNoRows) {
		acc = sessionInfoAccumulator{info: SessionInfo{Path: id}, usageIndex: map[string]int{}, attributedIDs: map[string]struct{}{}}
		if _, err := decodeSessionHeader([]byte(header)); err != nil {
			return errors.New("invalid session header")
		}
		if !foldSessionInfoLine(&acc, []byte(header)) {
			return errors.New("invalid session header")
		}
	} else if err != nil {
		return err
	} else {
		var snap infoSnapshot
		if err := json.Unmarshal([]byte(raw), &snap); err != nil {
			return err
		}
		acc = snap.accumulator()
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,line FROM session_entries WHERE session_id=? AND seq>? ORDER BY seq`, id, seq)
	if err != nil {
		return err
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&seq, &line); err != nil {
			rows.Close()
			return err
		}
		if !foldSessionInfoLine(&acc, []byte(line)) {
			rows.Close()
			return errors.New("invalid session entry")
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	payload, err := json.Marshal(snapshotInfo(acc))
	if err != nil {
		return err
	}
	info := finishSessionInfo(acc)
	summary, err := json.Marshal(info)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_info_stats(session_id,through_seq,info,summary) VALUES(?,?,?,?) ON CONFLICT(session_id) DO UPDATE SET through_seq=excluded.through_seq,info=excluded.info,summary=excluded.summary`, id, seq, string(payload), string(summary)); err != nil {
		return err
	}
	*result = info
	return nil
}

func init() {
	db.RegisterImporter(db.Importer{Area: "sessions_info", Run: func(ctx context.Context, home string, d *db.DB) error {
		rows, err := d.QueryContext(ctx, `SELECT s.id FROM sessions s LEFT JOIN session_info_stats c ON c.session_id=s.id WHERE c.session_id IS NULL OR c.through_seq < COALESCE((SELECT MAX(seq) FROM session_entries WHERE session_id=s.id),0)`)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		const batchSize = 50
		for start := 0; start < len(ids); start += batchSize {
			end := min(start+batchSize, len(ids))
			if err := d.Tx(ctx, func(tx *sql.Tx) error {
				for _, id := range ids[start:end] {
					var info SessionInfo
					if err := foldInfoTx(ctx, tx, id, &info); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}})
}
