package daemon

import (
	"strings"
	"testing"
	"time"
)

func TestSideQuestionAdmissionReportsSpecificRejections(t *testing.T) {
	var manager SideQuestionManager
	if _, err := manager.StartWithError("sq-1", "client-1", "sess-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.StartWithError("sq-1", "client-2", "sess-1"); err == nil || err.Error() != "Side question already exists: sq-1" {
		t.Fatalf("duplicate ID error = %v", err)
	}
	if _, err := manager.StartWithError("sq-2", "client-1", "sess-1"); err == nil || err.Error() != "A side question is already running for this client and session" {
		t.Fatalf("duplicate client error = %v", err)
	}
	manager.AbortAll()
	if _, err := manager.StartWithError("sq-3", "client-3", "sess-1"); err == nil || !strings.Contains(err.Error(), "Active session sess-1 is closing") {
		t.Fatalf("closing error = %v", err)
	}
	manager.Finish("sq-1")
}

func TestSideQuestionAbortAllWaitsForTerminalEvent(t *testing.T) {
	var manager SideQuestionManager
	ctx, err := manager.StartWithError("sq-1", "client-1", "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	settled := make(chan bool, 1)
	go func() { settled <- manager.AbortAllAndSettle(5 * time.Second) }()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("abort did not cancel the side question")
	}
	select {
	case ok := <-settled:
		t.Fatalf("settled before terminal event: %t", ok)
	default:
	}
	manager.Finish("sq-1")
	select {
	case ok := <-settled:
		if !ok {
			t.Fatal("side question did not settle")
		}
	case <-time.After(time.Second):
		t.Fatal("settle did not wake after terminal event")
	}
}
