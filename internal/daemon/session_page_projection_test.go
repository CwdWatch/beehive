package daemon

import (
	"context"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
	"testing"
)

func TestSavedSessionPageProjectsState(t *testing.T) {
	dir := t.TempDir()
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"old", "new"} {
		header := fmt.Sprintf(`{"type":"session","id":%q,"timestamp":"2026-01-0%dT00:00:00.000Z","cwd":"/tmp"}`, name, i+1)
		if err := transcripts.Create(context.Background(), name, header); err != nil {
			t.Fatal(err)
		}
	}
	limit := 1
	first, err := ScanSavedSessions(dir, nil, &limit, nil, "id", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Sessions) != 1 || first.Sessions[0]["id"] != "new" || first.Remaining != 1 || first.NextCursor == nil {
		t.Fatalf("first page: %#v", first)
	}
	if state, ok := first.Sessions[0]["state"]; !ok || state != nil {
		t.Fatalf("state: %#v", first.Sessions[0])
	}
	second, err := ScanSavedSessions(dir, first.NextCursor, &limit, nil, "id", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Sessions) != 1 || second.Sessions[0]["id"] != "old" || second.Remaining != 0 || second.NextCursor != nil {
		t.Fatalf("second page: %#v", second)
	}
}
