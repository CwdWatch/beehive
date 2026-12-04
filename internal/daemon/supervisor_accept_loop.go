package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
)

const (
	AcceptBackoff                      = time.Second
	AcceptGiveUpAfter           uint32 = 60
	AcceptRecoverableStormAfter uint32 = 8
)

// AcceptRetryDelay pauses between hard failures; cancellation ends the pause early.
func AcceptRetryDelay(ctx context.Context) bool {
	timer := time.NewTimer(AcceptBackoff)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// ServeAcceptLoop serves accepted connections until cancellation or the hard-error
// budget is exhausted. Each connection resets both consecutive-error counters.
func ServeAcceptLoop(ctx context.Context, listener net.Listener, serve func(net.Conn)) error {
	defer listener.Close()
	var failures, recoverable uint32
	for ctx.Err() == nil {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if isRecoverableAcceptError(err) {
				recoverable++
				if recoverable >= AcceptRecoverableStormAfter {
					AcceptRetryDelay(ctx)
					recoverable = 0
				}
				continue
			}
			recoverable = 0
			failures++
			if failures >= AcceptGiveUpAfter {
				return fmt.Errorf("supervisor accept: %w", err)
			}
			if !AcceptRetryDelay(ctx) {
				return nil
			}
			continue
		}
		failures, recoverable = 0, 0
		go serve(conn)
	}
	return nil
}

func isRecoverableAcceptError(err error) bool {
	return errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EINTR)
}
