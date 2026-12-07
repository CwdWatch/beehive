package daemon

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

func TestLineWriterRPCResponseOrder(t *testing.T) {
	var output bytes.Buffer
	writer := NewLineWriter(&output)
	writer.Write(RPCSuccess("q1", true, "get_commands", RPCResponseData{Present: true, Value: map[string]any{"commands": []any{}}}))
	writer.Close()
	want := "{\"id\":\"q1\",\"type\":\"response\",\"command\":\"get_commands\",\"success\":true,\"data\":{\"commands\":[]}}\n"
	if got := output.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

type rpcFailWriter struct{}

func (rpcFailWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

type rpcBlockingWriter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *rpcBlockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

func TestLineWriterOrdersAndDrainsFrames(t *testing.T) {
	var output bytes.Buffer
	writer := NewLineWriter(&output)
	writer.Write(map[string]any{"first": 1})
	writer.Write(map[string]any{"second": "two"})
	writer.Drain()
	if got, want := output.String(), "{\"first\":1}\n{\"second\":\"two\"}\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
	if err := writer.Err(); err != nil {
		t.Fatalf("writer error = %v", err)
	}
	writer.Close()
}

func TestLineWriterReportsSerializationAndOutputErrors(t *testing.T) {
	serializationWriter := NewLineWriter(io.Discard)
	serializationWriter.Write(map[string]any{"bad": make(chan int)})
	serializationWriter.Drain()
	if err := serializationWriter.Err(); err == nil {
		t.Fatal("expected serialization error")
	}
	serializationWriter.Close()

	outputWriter := NewLineWriter(rpcFailWriter{})
	outputWriter.Write(map[string]any{"valid": true})
	outputWriter.Drain()
	if err := outputWriter.Err(); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("writer error = %v, want %v", err, io.ErrClosedPipe)
	}
	outputWriter.Close()
}

func TestLineWriterDrainWithinDoesNotWaitForBlockedOutput(t *testing.T) {
	output := &rpcBlockingWriter{started: make(chan struct{}), release: make(chan struct{})}
	writer := NewLineWriter(output)
	writer.Write(map[string]any{"event": "blocked"})
	select {
	case <-output.started:
	case <-time.After(time.Second):
		t.Fatal("output writer was not entered")
	}
	drained := make(chan struct{})
	go func() {
		writer.DrainWithin(25 * time.Millisecond)
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("bounded drain waited for blocked output")
	}
	close(output.release)
	writer.Drain()
	writer.Close()
	if err := writer.Err(); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("writer error = %v", err)
	}
}
