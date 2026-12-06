package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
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
