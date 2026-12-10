package daemon

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/db"
)

func readImportedLegacyRegistry(home, parent string) []LegacyRLMSubagentEntry {
	d, err := db.OpenHome(home)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bh-daemon: open legacy subagent registry database: %v\n", err)
		return nil
	}
	rows, err := d.Query(`SELECT payload FROM rlm_legacy_registry WHERE parent=? ORDER BY child_id`, CanonicalSessionPath(parent))
	if err != nil {
		fmt.Fprintf(os.Stderr, "bh-daemon: read legacy subagent registry %s: %v\n", parent, err)
		return nil
	}
	defer rows.Close()
	var out []LegacyRLMSubagentEntry
	for rows.Next() {
		var payload string
		var entry LegacyRLMSubagentEntry
		if err := rows.Scan(&payload); err != nil {
			fmt.Fprintf(os.Stderr, "bh-daemon: scan legacy subagent registry %s: %v\n", parent, err)
			return nil
		}
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			fmt.Fprintf(os.Stderr, "bh-daemon: decode legacy subagent registry %s: %v\n", parent, err)
			continue
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "bh-daemon: read legacy subagent registry %s: %v\n", parent, err)
		return nil
	}
	return out
}
