package daemon

import (
	"os"
	"os/signal"
	"syscall"
)

// SignalDrain installs SIGTERM/SIGINT handlers and drains until a repeated signal forces exit.
// begin returns false once shutdown has started; force is invoked on that second request.
func SignalDrain(begin func() bool, force func()) func() {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ch {
			if !begin() {
				force()
				return
			}
		}
	}()
	return func() { signal.Stop(ch); close(ch); <-done }
}
