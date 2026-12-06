package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestRegistrationUsesLatestDurableIDAfterBurst(t *testing.T) {
	h := &RegistrationHandle{signals: make(chan struct{}, 1)}
	task := &registrationTask{handle: h}
	client, supervisor := net.Pipe()
	defer client.Close()
	defer supervisor.Close()
	if err := supervisor.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Both updates arrive before the registration loop can receive the wake.
	h.NotifySessionCreated("first")
	h.NotifySessionCreated("latest")
	settled := make(chan error, 1)
	go func() { settled <- task.hold(ctx, bufio.NewReader(client), client) }()
	var frame struct {
		ID      string
		Command struct{ SessionID string }
	}
	if err := json.NewDecoder(supervisor).Decode(&frame); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(supervisor).Encode(map[string]any{"id": frame.ID, "success": true}); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-settled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("registration loop did not stop")
	}
	if current := h.currentSessionID(); frame.Command.SessionID != "latest" || current == nil || *current != "latest" {
		t.Fatalf("registered %q; expected latest durable ID to be sent and retained", frame.Command.SessionID)
	}
}
