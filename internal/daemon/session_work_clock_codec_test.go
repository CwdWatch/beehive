package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func seedDBTranscript(t *testing.T, rows string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(rows), "\n")
	var header struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), header.ID, lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), header.ID, lines[1:]...); err != nil {
		t.Fatal(err)
	}
	return header.ID
}

func TestPersistedCompactionClockRecords(t *testing.T) {
	cases := []struct {
		name, newest string
		wantMS       uint64
		wantEpoch    string
	}{
		{"invalid newest is skipped", `{"type":"session_work_clock","timestamp":"2026-01-01T00:00:00Z","id":"b","parentId":"a","activeMsSinceCompaction":"bad","compactionEpoch":"wrong"}`, 17, "old"},
		{"null active time is skipped", `{"type":"session_work_clock","timestamp":"2026-01-01T00:00:00Z","id":"b","parentId":"a","activeMsSinceCompaction":null}`, 17, "old"},
		{"newest valid clock wins", `{"type":"session_work_clock","timestamp":"2026-01-01T00:00:00Z","id":"b","parentId":"a","activeMsSinceCompaction":42,"compactionEpoch":"new"}`, 42, "new"},
		{"newest compaction resets clock", `{"type":"compaction","timestamp":"2026-01-01T00:00:00Z","id":"b","parentId":"a"}`, 0, "b"},
		{"empty epoch remains present", `{"type":"session_work_clock","timestamp":"2026-01-01T00:00:00Z","id":"b","parentId":"a","activeMsSinceCompaction":23,"compactionEpoch":""}`, 23, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
				`{"type":"session_work_clock","timestamp":"2026-01-01T00:00:00Z","id":"a","parentId":null,"activeMsSinceCompaction":17,"compactionEpoch":"old"}` + "\n" + tc.newest + "\n"
			path := seedDBTranscript(t, rows)
			store, err := OpenSessionFile(path)
			if err != nil {
				t.Fatal(err)
			}
			ms, epoch := store.CompactionClockState()
			if ms != tc.wantMS || epoch == nil || *epoch != tc.wantEpoch {
				t.Fatalf("clock = (%d, %v), want (%d, %q)", ms, epoch, tc.wantMS, tc.wantEpoch)
			}
		})
	}
}

func TestCompactionClockInvalidEpochIsAbsent(t *testing.T) {
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"session_work_clock","timestamp":"2026-01-01T00:00:00Z","id":"a","parentId":null,"activeMsSinceCompaction":23,"compactionEpoch":42}` + "\n"
	path := seedDBTranscript(t, rows)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ms, epoch := store.CompactionClockState()
	if ms != 23 || epoch != nil {
		t.Fatalf("clock = (%d, %v), want (23, nil)", ms, epoch)
	}
}
