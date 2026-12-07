package core

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestKernelExecuteRequestWireOrderAndEncoding(t *testing.T) {
	m := NewReplKernelManager(KernelManagerOptions{})
	i := m.inner
	frames := make(chan string, 1)
	i.writeProtocolFrame = func(raw json.RawMessage) error {
		frames <- string(raw)
		i.guardedMu.Lock()
		execution := i.guarded.activeExecution
		i.guardedMu.Unlock()
		i.finishActiveExecution(execution)
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := m.executeInner(Request{Type: "execute", Code: "print('<&>\u2028\\u003c')"}, ExecuteOptions{}, time.Now(), nil, nil)
		done <- err
	}()
	frame := <-frames
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var payload struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(frame), &payload); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"type":"execute","code":"print('<&> \\u003c')","id":%q}`, payload.ID)
	if frame != want {
		t.Fatalf("frame = %s, want %s", frame, want)
	}
}
