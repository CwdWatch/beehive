package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestSupervisorLinkPreservesWorkflowOutputIntegers(t *testing.T) {
	listener, err := net.Listen("unix", t.TempDir()+"/s")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		if _, err = fmt.Fprintln(conn, `{"type":"daemon_hello"}`); err == nil {
			_, err = bufio.NewReader(conn).ReadString('\n')
		}
		if err == nil {
			_, err = fmt.Fprintln(conn, `{"type":"response","id":"link-1","success":true,"data":{"output":{"count":9007199254740993}}}`)
		}
		done <- err
	}()
	data, err := NewSupervisorLink(listener.Addr().String()).RequestSuccess(map[string]any{"type": "get_workflow_run"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"output":{"count":9007199254740993}}` {
		t.Fatalf("workflow output = %s", encoded)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSupervisorChildObservationAcceptsLinkNumbers(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{ChildID: "child"})
	summary := map[string]any{"rosterDeltaSequence": json.Number("9007199254740993"), "toolUseCount": json.Number("7")}
	if !children.ObserveLiveState("child", summary, 1, childObservationRoster) {
		t.Fatal("observation rejected")
	}
	record := children.Find("child")
	if record.liveObservation.sequence == nil || *record.liveObservation.sequence != 9007199254740993 || record.toolUseCount == nil || *record.toolUseCount != 7 {
		t.Fatalf("observation = %+v, tool count = %v", record.liveObservation, record.toolUseCount)
	}
}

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
