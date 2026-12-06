package core

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type observedPluginInput struct {
	io.WriteCloser
	started chan struct{}
}

func (w observedPluginInput) Write(data []byte) (int, error) {
	close(w.started)
	return w.WriteCloser.Write(data)
}

func TestAgentSessionCloseStopsPluginHostAndRejectsLateCalls(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	input, output := io.Pipe()
	started := make(chan struct{})
	host := &PluginHost{cmd: cmd, stdin: observedPluginInput{output, started}, lines: bufio.NewReader(strings.NewReader(""))}
	t.Cleanup(host.Close)
	t.Cleanup(func() { _ = input.Close() })
	session := &AgentSession{Plugins: NewSessionPlugins(host, RouteSession{})}
	result := make(chan error, 1)
	go func() {
		_, err := host.call(context.Background(), "hook", nil, "fixture", time.Minute)
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("hook request did not start writing")
	}
	closed := make(chan struct{})
	go func() { session.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("session close waited for the blocked hook")
	}
	select {
	case err := <-result:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("in-flight hook got %v, want a closed host", err)
		}
	case <-time.After(time.Second):
		t.Fatal("session close left the hook blocked")
	}
	if host.cmd != nil {
		t.Fatal("session close left the hook host running")
	}
	if _, err := host.call(context.Background(), "hook", nil, "fixture", time.Second); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("late hook got %v, want a closed host", err)
	}
}

func TestPluginHostStopsBlockedRequestWrites(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cancelCall bool
	}{
		{name: "exchange timeout"},
		{name: "caller cancellation", cancelCall: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			input, output := io.Pipe()
			started := make(chan struct{})
			host := &PluginHost{cmd: cmd, stdin: observedPluginInput{output, started}, lines: bufio.NewReader(strings.NewReader(""))}
			t.Cleanup(host.Close)
			t.Cleanup(func() { _ = input.Close() })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			timeout := 20 * time.Millisecond
			if tc.cancelCall {
				timeout = time.Minute
			}
			result := make(chan error, 1)
			go func() {
				_, err := host.call(ctx, "route", nil, "fixture", timeout)
				result <- err
			}()
			if tc.cancelCall {
				select {
				case <-started:
					cancel()
				case <-time.After(time.Second):
					t.Fatal("plugin request did not start writing")
				}
			}
			select {
			case err := <-result:
				if tc.cancelCall && !errors.Is(err, context.Canceled) || !tc.cancelCall && (err == nil || !strings.Contains(err.Error(), "timed out")) {
					t.Fatalf("unexpected result: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("plugin turn remained blocked writing to stdin")
			}
			if host.cmd != nil {
				t.Fatal("blocked plugin host was not reaped")
			}
		})
	}
}
