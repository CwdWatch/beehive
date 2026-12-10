package core

import (
	"encoding/json"
	"testing"
)

func TestContinueFindsNewestSessionBeforeUnixEpoch(t *testing.T) {
	home := t.TempDir()
	for _, row := range []struct{ id, stamp string }{{"older", "1969-12-31T23:58:00Z"}, {"newer", "1969-12-31T23:59:00Z"}} {
		header, err := json.Marshal(map[string]string{"id": row.id, "timestamp": row.stamp, "cwd": home})
		if err != nil {
			t.Fatal(err)
		}
		seedDiscoveryHeader(t, home, row.id, string(header))
	}
	if got := FindMostRecentSessionForCWD(home, home); got == nil || *got != "newer" {
		t.Fatalf("most recent = %v", got)
	}
}
