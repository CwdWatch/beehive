package core

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestDeferredDigestPersistsAsCustomMessageForRestart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := Persisted(dir, dir)
	session := NewAgentSession(nil, store, nil)
	row := HarnessDigestPromptRow("synthetic digest", 1, "synthetic fingerprint")
	persistEvent(session, agent.AgentEvent{Kind: "messageEnd", Message: &row})
	entries := store.retainedEntries()
	if len(entries) != 2 || entries[1].Type != "custom_message" {
		t.Fatalf("deferred digest entry type = %s; want custom_message", entries[len(entries)-1].Type)
	}
	if err := store.flushNow(); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, store.SessionFile())
	details := latestTypedDigestDetails(reopened.ActiveContext().Messages)
	if details == nil || details.Digest != "synthetic digest" || details.StateFingerprint == nil || *details.StateFingerprint != "synthetic fingerprint" {
		t.Fatalf("restart digest details = %#v", details)
	}
}
