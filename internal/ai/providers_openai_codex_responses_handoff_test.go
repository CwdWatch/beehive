package ai

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"time"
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
func TestCodexWebsocketDisconnectClosesStreamAfterBufferedEvents(t *testing.T) {
	client, server := net.Pipe()
	worker := websocketWorker(&codexWebsocketConn{Conn: client, reader: bufio.NewReader(client)}, 1)
	t.Cleanup(worker.Close)
	t.Cleanup(func() { _ = server.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	requestRead := make(chan struct{})
	go func() {
		var header [2]byte
		if _, err := io.ReadFull(server, header[:]); err != nil {
			return
		}
		if _, err := io.CopyN(io.Discard, server, int64(header[1]&0x7f)+4); err != nil {
			return
		}
		for range 64 {
			if _, err := server.Write(codexServerFrame(0x1, 0, true, []byte(`{"type":"response.created"}`))); err != nil {
				return
			}
		}
		_ = server.Close()
		close(requestRead)
	}()
	events, err := (&AcquiredConnection{worker: worker}).SendRequest(ctx, []byte(`{"model":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-requestRead:
	case <-ctx.Done():
		t.Fatal("server did not send events")
	}
	var terminal *CodexStreamError
	for {
		select {
		case item, ok := <-events:
			if !ok {
				if terminal == nil || terminal.Transport == nil {
					t.Fatalf("stream lost its disconnect error: %+v", terminal)
				}
				return
			}
			if item.Terminal != nil {
				terminal = item.Terminal
			}
		case <-ctx.Done():
			t.Fatal("stream did not close after disconnect")
		}
	}
}
