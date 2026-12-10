package core

import (
	"path/filepath"
	"testing"
)

func TestTryEditedSystemPromptDuringEdit(t *testing.T) {
	prompt, err := OpenSessionPrompt(SystemPromptBreakdown{}, "")
	if err != nil {
		t.Fatal(err)
	}
	session := &AgentSession{PromptSegments: prompt}
	session.promptMu.Lock()
	got := session.TryEditedSystemPrompt()
	session.promptMu.Unlock()
	if got != nil {
		t.Fatalf("try returned %q while prompt mutex held; want nil", *got)
	}

	start := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		<-start
		_, err := session.EditPromptSegments(&PromptSegmentEdit{Kind: "add", Name: "test", Body: "value"})
		done <- err
	}()
	close(start)
	session.TryEditedSystemPrompt()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPromptEditsPersist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	dir := filepath.Join(home, "session-artifacts", "session")
	prompt, err := OpenSessionPrompt(SystemPromptBreakdown{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := prompt.Edit(PromptSegmentEdit{Kind: "add", Name: "guidance", Body: "A < B"}); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenSessionPrompt(SystemPromptBreakdown{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Effective() != "A < B" {
		t.Fatalf("got %q", restored.Effective())
	}
}
