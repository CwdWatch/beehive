package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

// A message that arrives before the first turn builds the core session must still reach the inbox.
func TestRestoredSessionHasInboxBeforeFirstTurn(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	d, err := db.OpenHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	mailbox, err := core.OpenMailboxDB(d, store.Header.ID)
	if err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}}
	if _, _, err := restoreInboxMailbox(mailbox, engine, store, nil, nil); err != nil {
		t.Fatal(err)
	}
	if engine.Inbox() == nil {
		t.Fatal("restored session has no inbox until its first turn")
	}
}
