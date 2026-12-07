package ai

import (
	"bufio"
	"context"
	"net"
	"testing"
)

func TestCodexWebsocketEventHandoffAllowsNormalization(t *testing.T) {
	for i := 0; i < 200; i++ {
		client, server := net.Pipe()
		conn := &codexWebsocketConn{Conn: client, reader: bufio.NewReader(client)}
		events := make(chan WorkerEvent)
		done := make(chan CodexStreamError, 1)
		go func() { done <- readWebsocketEvents(conn, events, context.Background()) }()
		go func() {
			defer server.Close()
			_, _ = server.Write(codexServerFrame(0x1, 0, true, []byte(`{"type":"response.done","response":{"status":"completed"}}`)))
		}()
		event := <-events
		mapped, err := MapCodexEvent(event.Event)
		if err != nil || !mapped.Done || mapped.Event["type"] != "response.completed" {
			t.Fatalf("normalization = %#v, %v", mapped, err)
		}
		result := <-done
		client.Close()
		if result.Transport != nil || result.Protocol != nil || result.Aborted {
			t.Fatalf("terminal = %#v", result)
		}
	}
}
