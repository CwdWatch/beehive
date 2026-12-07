package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestHeartbeatInboxPersistsOrderedCustomMetadata(t *testing.T) {
	dir := t.TempDir()
	inbox := OpenSessionInbox(dir)
	notice, ok := HeartbeatNoticeFields("job", CustomMessage{Content: types.UserContent{Text: "tick"}, Details: json.RawMessage(`{"z":{"b":1,"a":2},"a":3}`)})
	if !ok {
		t.Fatal("notice rejected")
	}
	inbox.Push(notice, 1)
	want := `{"kind":"counter","nextId":0}` + "\n" + `{"kind":"message","id":"inbox-1","class":"heartbeat","arrivedAtMs":1,"sender":"job","text":"tick","meta":{"z":{"b":1,"a":2},"a":3}}` + "\n"
	got, err := os.ReadFile(filepath.Join(dir, InboxJournalFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("journal = %s, want %s", got, want)
	}
}
