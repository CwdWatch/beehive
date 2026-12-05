package daemon

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

type acceptResult struct {
	conn net.Conn
	err  error
}
type scriptedListener struct {
	results []acceptResult
	closed  bool
	cancel  context.CancelFunc
}

func (l *scriptedListener) Accept() (net.Conn, error) {
	if len(l.results) == 0 {
		l.cancel()
		return nil, errors.New("unexpected accept")
	}
	r := l.results[0]
	l.results = l.results[1:]
	return r.conn, r.err
}
func (l *scriptedListener) Close() error   { l.closed = true; return nil }
func (l *scriptedListener) Addr() net.Addr { return nil }
func TestServeAcceptLoopRecoverableErrorsAndResetsBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	l := &scriptedListener{cancel: cancel, results: []acceptResult{{err: syscall.ECONNABORTED}, {err: syscall.ECONNRESET}, {conn: a}}}
	served := make(chan struct{}, 1)
	if err := ServeAcceptLoop(ctx, l, func(net.Conn) { served <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	if !l.closed {
		t.Fatal("listener not closed")
	}
	select {
	case <-served:
	case <-time.After(time.Second):
		t.Fatal("accepted connection not served")
	}
}
