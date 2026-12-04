package ai

import (
	"bytes"
	"io"
	"testing"
)

type testReadWriteCloser struct{ *bytes.Reader }

func (testReadWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (testReadWriteCloser) Close() error                { return nil }

var _ io.ReadWriteCloser = testReadWriteCloser{}

func TestTrackedReadWriteCloserObservesReadFrames(t *testing.T) {
	payload := []byte{0, 0, 0, 1, 0, 0, 0, 1}
	wire := []byte{0, 0, 8, 7, 0, 0, 0, 0, 0}
	wire = append(wire, payload...)
	stream, observer := newTrackedReadWriteCloser(testReadWriteCloser{bytes.NewReader(wire)})
	buf := make([]byte, len(wire))
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatal(err)
	}
	if got := observer.lastCode(); got == nil || *got != 1 {
		t.Fatalf("code=%v", got)
	}
}
