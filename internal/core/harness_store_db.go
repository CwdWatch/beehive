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

func harnessAddress(dir string, scope HarnessScope) (string, string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	var home, key string
	switch scope {
	case HarnessScopeGlobal:
		home, key = filepath.Dir(dir), "global"
	case HarnessScopeGroup:
		home, key = filepath.Dir(filepath.Dir(filepath.Dir(dir))), "group:"+filepath.Base(dir)
	case HarnessScopeLocal:
		key = "local:" + filepath.Base(filepath.Dir(dir))
		p := dir
		for {
			if filepath.Base(p) == "session-artifacts" {
				home = filepath.Dir(p)
				break
			}
			next := filepath.Dir(p)
			if next == p {
				break
			}
			p = next
		}
		if home == "" {
			home = filepath.Dir(dir)
			key = "local:" + filepath.Base(dir)
		}
	default:
		return "", "", fmt.Errorf("unknown harness scope %q", scope)
	}
	return home, key, nil
}

func harnessStore(dir string, scope HarnessScope) (*db.DB, string, error) {
	home, key, err := harnessAddress(dir, scope)
	if err != nil {
		return nil, "", err
	}
	d, err := db.OpenHome(home)
	return d, key, err
}

func harnessDirScope(dir string) HarnessScope {
	clean := filepath.Clean(dir)
	parts := strings.Split(clean, string(filepath.Separator))
	for _, part := range parts {
		if part == "session-artifacts" {
			return HarnessScopeLocal
		}
	}
	if filepath.Base(filepath.Dir(dir)) == "groups" {
		return HarnessScopeGroup
	}
	return HarnessScopeGlobal
}

type harnessQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readHarnessDB(ctx context.Context, q harnessQuery, key string, scope HarnessScope) (HarnessState, error) {
	state := EmptyHarnessState()
	rows, err := q.QueryContext(ctx, `SELECT kind,id,payload FROM harness_entries WHERE scope=? ORDER BY kind,id`, key)
	if err != nil {
		return state, err
	}
	for rows.Next() {
		var kind, id, payload string
		if err = rows.Scan(&kind, &id, &payload); err != nil {
			rows.Close()
			return state, err
		}
		var entry HarnessEntry
		if err = json.Unmarshal([]byte(payload), &entry); err != nil {
			rows.Close()
			return state, err
		}
		if entry.Scope == nil {
			entry.Scope = &scope
		}
		if state.Entries[RefinementKind(kind)] == nil {
			state.Entries[RefinementKind(kind)] = map[string]HarnessEntry{}
		}
		state.Entries[RefinementKind(kind)][id] = entry
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return state, err
	}
	rows, err = q.QueryContext(ctx, `SELECT payload FROM harness_refinements WHERE scope=? ORDER BY seq`, key)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var payload string
		if err = rows.Scan(&payload); err != nil {
			return state, err
		}
		var event HarnessRefinementEvent
		if err = json.Unmarshal([]byte(payload), &event); err != nil {
			return state, err
		}
		state.Refinements = append(state.Refinements, event)
	}
	return state, rows.Err()
}

func writeHarnessDiff(ctx context.Context, tx *sql.Tx, key string, before, after HarnessState) error {
	for kind, rows := range before.Entries {
		for id := range rows {
			if _, ok := after.Entries[kind][id]; !ok {
				if _, err := tx.ExecContext(ctx, `DELETE FROM harness_entries WHERE scope=? AND kind=? AND id=?`, key, kind, id); err != nil {
					return err
				}
			}
		}
	}
	for kind, rows := range after.Entries {
		for id, entry := range rows {
			b, err := json.Marshal(entry)
			if err != nil {
				return err
			}
			old, ok := before.Entries[kind][id]
			if ok {
				prior, err := json.Marshal(old)
				if err != nil {
					return err
				}
				if string(prior) == string(b) {
					continue
				}
				var original string
				if err := tx.QueryRowContext(ctx, `SELECT payload FROM harness_entries WHERE scope=? AND kind=? AND id=?`, key, kind, id).Scan(&original); err != nil {
					return err
				}
				var existing, updated map[string]json.RawMessage
				if err := json.Unmarshal([]byte(original), &existing); err != nil {
					return err
				}
				if err := json.Unmarshal(b, &updated); err != nil {
					return err
				}
				for field, value := range updated {
					existing[field] = value
				}
				b, err = json.Marshal(existing)
				if err != nil {
					return err
				}
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO harness_entries(scope,kind,id,payload,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(scope,kind,id) DO UPDATE SET payload=excluded.payload,updated_at=excluded.updated_at`, key, kind, id, string(b), entry.UpdatedAt); err != nil {
				return err
			}
		}
	}
	if len(after.Refinements) < len(before.Refinements) {
		return fmt.Errorf("cannot remove harness refinements")
	}
	var nextSeq int
	if len(after.Refinements) > len(before.Refinements) {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), -1) + 1 FROM harness_refinements WHERE scope=?`, key).Scan(&nextSeq); err != nil {
			return err
		}
	}
	for i, event := range after.Refinements {
		b, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if i < len(before.Refinements) {
			prior, err := json.Marshal(before.Refinements[i])
			if err != nil {
				return err
			}
			if string(prior) != string(b) {
				return fmt.Errorf("cannot rewrite harness refinements")
			}
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO harness_refinements(scope,seq,id,payload) VALUES(?,?,?,?)`, key, nextSeq, event.ID, string(b)); err != nil {
			return err
		}
		nextSeq++
	}
	return nil
}
