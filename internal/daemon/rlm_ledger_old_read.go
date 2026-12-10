package daemon

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/db"
)

func readImportedLegacyRegistry(home, parent string) []LegacyRLMSubagentEntry {
	d, err := db.OpenHome(home)
	if err != nil {
		return nil
	}
	rows, err := d.Query(`SELECT payload FROM rlm_legacy_registry WHERE parent=? ORDER BY child_id`, CanonicalSessionPath(parent))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LegacyRLMSubagentEntry
	for rows.Next() {
		var payload string
		var entry LegacyRLMSubagentEntry
		if rows.Scan(&payload) == nil && json.Unmarshal([]byte(payload), &entry) == nil {
			out = append(out, entry)
		}
	}
	return out
}
