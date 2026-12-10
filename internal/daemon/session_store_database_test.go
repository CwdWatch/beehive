package daemon

import (
	"testing"
)

func TestSessionFileDatabaseRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	s := NewSessionFile(home, nil, 0)
	s.Path = s.Header.ID
	if err := s.Rewrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PersistEntry("session_info", sessionEntryFields(map[string]string{"name": "first"}), NowISO()); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSessionFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Header.ID != s.Header.ID || len(reopened.Entries) != 1 || reopened.Entries[0].Type != "session_info" {
		t.Fatalf("unexpected session: %#v", reopened)
	}
}
