package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestSupervisorLinkSkipsWhitespaceAndBroadcasts(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		_, err := bufio.NewReader(server).ReadString('\n')
		if err == nil {
			_, err = fmt.Fprint(server, "  \t\n{\"type\":\"event\"}\n{\"type\":\"response\",\"id\":\"link-1\",\"success\":true}\n")
		}
		done <- err
	}()
	c := linkClient{conn: client, reader: bufio.NewReader(client)}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := c.request(ctx, map[string]any{"type": "list"})
	if err != nil || !response.Success {
		t.Fatalf("request: response=%+v err=%v", response, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowCommandCancellationClosesRequestConnection(t *testing.T) {
	listener, err := net.Listen("unix", t.TempDir()+"/s")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ready := make(chan struct{})
	closed := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			closed <- err
			return
		}
		defer conn.Close()
		_, _ = fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
		reader := bufio.NewReader(conn)
		if _, err = reader.ReadString('\n'); err != nil {
			closed <- err
			return
		}
		close(ready)
		_, err = reader.ReadString('\n')
		closed <- err
	}()
	host := &rlmChildSessionsExtra{link: NewSupervisorLink(listener.Addr().String())}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := host.CommandContext(ctx, DaemonCommand{Type: "prompt_and_wait"}, time.Minute)
		done <- err
	}()
	<-ready
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
	if err := <-closed; !errors.Is(err, io.EOF) {
		t.Fatalf("connection read error = %v, want EOF", err)
	}
}

func TestSupervisorLinkReadDeadlineIsTimeout(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() { _, _ = bufio.NewReader(server).ReadString('\n') }()
	c := linkClient{conn: client, reader: bufio.NewReader(client)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.request(ctx, map[string]any{"type": "list"})
	var timeout LinkTimeout
	if !errors.As(err, &timeout) {
		t.Fatalf("expected LinkTimeout, got %v", err)
	}
}
