package daemon

import (
	"bytes"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"
)

func TestAttachedAcpSessionListWire(t *testing.T) {
	client, server := net.Pipe()
	link := newAttachedDaemonLink(client)
	defer link.Close()
	defer server.Close()
	if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	serverDone := make(chan error, 1)
	go func() {
		var request struct {
			ID      string         `json:"id"`
			Command map[string]any `json:"command"`
		}
		if err := json.NewDecoder(server).Decode(&request); err != nil {
			serverDone <- err
			return
		}
		serverDone <- json.NewEncoder(server).Encode(map[string]any{
			"type": "response", "id": request.ID, "success": true,
			"data": map[string]any{"sessions": []any{
				map[string]any{"id": "saved", "cwd": "/work", "name": "Project <&", "modified": "2026-01-02T03:04:05Z", "rlmDepth": 0, "messageCount": 2},
				map[string]any{"id": "child", "cwd": "/work", "rlmDepth": 1, "messageCount": 2},
			}, "nextCursor": nil},
		})
	}()
	state := NewAcpDaemonState(AcpDaemonBinding{ActiveSessionID: "active"})
	backend := &attachedAcpBackend{link: link, state: state}
	frames := make(AcpFrameSink, 1)
	var output bytes.Buffer
	writerDone := startAttachedAcpWriter(frames, &output)
	var handlers, prompts sync.WaitGroup
	events := &attachedAcpEventLoop{sessionChange: make(chan struct{}, 1)}
	if err := handleAttachedAcpInput(`{"jsonrpc":"2.0","id":9007199254740993,"method":"session/list","params":{"cwd":"/work"}}`, state, backend, "", frames, &handlers, &prompts, events); err != nil {
		t.Fatal(err)
	}
	handlers.Wait()
	frames <- AcpJSONRPCResponse("other", map[string]any{"sessions": []any{}, "nextCursor": nil})
	close(frames)
	if err := <-writerDone; err != nil {
		t.Fatal(err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	const want = `{"jsonrpc":"2.0","id":9007199254740993,"result":{"sessions":[{"sessionId":"saved","cwd":"/work","title":"Project <&","updatedAt":"2026-01-02T03:04:05Z"}],"nextCursor":null}}
{"id":"other","jsonrpc":"2.0","result":{"nextCursor":null,"sessions":[]}}`
	if got := output.String(); got != want+"\n" {
		t.Fatalf("got %q, want %q", got, want+"\n")
	}
}
