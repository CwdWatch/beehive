package web

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWebSocketFrameRoundTrip(t *testing.T) {
	var b bytes.Buffer
	payload := []byte(`{"type":"hello"}`)
	if err := writeFrame(&b, 1, payload); err != nil {
		t.Fatal(err)
	}
	op, _, got, err := readFrame(&b)
	if err != nil {
		t.Fatal(err)
	}
	if op != 1 || !bytes.Equal(got, payload) {
		t.Fatalf("got opcode %d payload %q", op, got)
	}
}

func TestBridgeForwardsJSONAndClosesOnDaemonDisconnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	s := &appState{options: WebOptions{SocketPath: path}}
	server := httptest.NewServer(http.HandlerFunc(s.bridge))
	defer server.Close()
	client, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(client, "GET /ws HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: test\r\n\r\n")
	reader := bufio.NewReader(client)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	daemon, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Close()
	if err := writeFrame(client, 1, []byte("{\n \"type\": \"resync\"\n}")); err != nil {
		t.Fatal(err)
	}
	daemonReader := bufio.NewReader(daemon)
	line, err := daemonReader.ReadString('\n')
	if err != nil || line != "{\"type\":\"resync\"}\n" {
		t.Fatalf("daemon got %q, %v", line, err)
	}
	// A large browser message arrives as a text frame plus continuation frames.
	for i, part := range []string{`{"type":`, `"pro`, `mpt"}`} {
		op := byte(0)
		if i == 0 {
			op = 1
		}
		header := []byte{op, byte(len(part))}
		if i == 2 {
			header[0] |= 0x80
		}
		if _, err := client.Write(append(header, part...)); err != nil {
			t.Fatal(err)
		}
	}
	line, err = daemonReader.ReadString('\n')
	if err != nil || line != "{\"type\":\"prompt\"}\n" {
		t.Fatalf("daemon got fragmented message %q, %v", line, err)
	}
	fmt.Fprint(daemon, "\r\n{\"event\":1}\r\n")
	op, _, payload, err := readFrame(reader)
	if err != nil || op != 1 || string(payload) != `{"event":1}` {
		t.Fatalf("frame %d %q: %v", op, payload, err)
	}
	daemon.Close()
	if _, _, _, err := readFrame(reader); err == nil {
		t.Fatal("websocket remained open after daemon disconnected")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("websocket did not close after daemon disconnected")
	}
}
