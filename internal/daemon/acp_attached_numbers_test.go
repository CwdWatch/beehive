package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
)

func TestAttachedDaemonPreservesNumbers(t *testing.T) {
	client, server := net.Pipe()
	link := newAttachedDaemonLink(client)
	defer link.Close()
	defer server.Close()
	go func() {
		_, _ = io.WriteString(server, `{"type":"session_event","value":9007199254740993}`+"\n")
	}()
	event := <-link.events
	encoded, err := MarshalRPC(event.frame)
	close(event.ack)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"type":"session_event","value":9007199254740993}` {
		t.Fatalf("event frame = %s", encoded)
	}
	go func() {
		var command map[string]any
		_ = json.NewDecoder(server).Decode(&command)
		_, _ = io.WriteString(server, `{"type":"response","id":"acp-1","success":true,"data":{"value":9007199254740993}}`+"\n")
	}()
	data, err := link.request(context.Background(), map[string]any{"type": "fixture"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = MarshalRPC(data)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"value":9007199254740993}` {
		t.Fatalf("response data = %s", encoded)
	}
}
