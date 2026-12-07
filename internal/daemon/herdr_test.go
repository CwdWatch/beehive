package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestHerdrConfigAndWireHelpers(t *testing.T) {
	if _, ok := HerdrConfigFromEnv(map[string]string{}); ok {
		t.Fatal("unset environment enabled reporter")
	}
	config, ok := HerdrConfigFromEnv(map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": " /tmp/pane.sock ", "HERDR_PANE_ID": " pane-1 ", herdrIdleDebounceEnv: "10", herdrRetryGraceEnv: "bad"})
	if !ok || config.socketPath != "/tmp/pane.sock" || config.paneID != "pane-1" || config.idleDebounce != 10*time.Millisecond || config.retryGrace != herdrDefaultRetryGrace {
		t.Fatalf("config=%#v ok=%v", config, ok)
	}
	if got := HerdrSocketTarget("/tmp/pane.sock", true); got != `\\.\pipe\/tmp/pane.sock` {
		t.Fatalf("windows socket target %q", got)
	}
	if got := HerdrSocketTarget(`\\.\PIPE\pane`, true); got != `\\.\PIPE\pane` {
		t.Fatalf("pipe target %q", got)
	}
	if got := ValidHerdrResumeArgv(nil); got != nil {
		t.Fatalf("resume=%v", got)
	}
	value := " id-1 "
	if got := ValidHerdrResumeArgv(&value); len(got) != 3 || got[2] != "id-1" {
		t.Fatalf("resume=%v", got)
	}
	messages := []map[string]any{{"role": "assistant", "stopReason": "error", "errorMessage": "bad"}, {"role": "assistant", "stopReason": "stop"}}
	if got := HerdrErrorHoldMessage(messages); got != nil {
		t.Fatalf("last settled row should not hold: %v", *got)
	}
}

func TestHerdrReporterPublishesLifecycleAndWorkerShutdownReleasesPane(t *testing.T) {
	// Keep the test name out of the path so it fits in sockaddr_un.
	dir, err := os.MkdirTemp("", "bh-herdr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "herdr.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	requests := make(chan map[string]any, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var req map[string]any
				if json.Unmarshal(line, &req) != nil {
					return
				}
				requests <- req
				_, _ = conn.Write([]byte("x"))
			}(conn)
		}
	}()
	config, ok := HerdrConfigFromEnv(map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": socket, "HERDR_PANE_ID": "pane-1", herdrIdleDebounceEnv: "10"})
	if !ok {
		t.Fatal("missing config")
	}
	generation := &atomic.Uint64{}
	generation.Store(1)
	path := "/sessions/s.jsonl"
	reporter := StartHerdrReporter(config, NewHerdrSessionRef(&path, nil), 1, generation)
	reporter.SessionStarted(false, NewHerdrSessionRef(&path, nil))
	reporter.RunStarted()
	reporter.RunEnded(nil, false)
	got := make([]map[string]any, 0, 4)
	deadline := time.After(5 * time.Second)
	for len(got) < 3 {
		select {
		case req := <-requests:
			got = append(got, req)
		case <-deadline:
			t.Fatalf("reports=%#v", got)
		}
	}
	states := []string{got[0]["params"].(map[string]any)["state"].(string), got[1]["params"].(map[string]any)["state"].(string), got[2]["params"].(map[string]any)["state"].(string)}
	if states[0] != "idle" || states[1] != "working" || states[2] != "idle" {
		t.Fatalf("states=%v", states)
	}
	if got[0]["method"] != "pane.report_agent" || got[0]["params"].(map[string]any)["agent_session_path"] != path {
		t.Fatalf("report=%#v", got[0])
	}
	worker := NewWorker(WorkerConfig{}, nil)
	worker.herdr = reporter
	if reply := worker.HandleShutdown(context.Background(), nil); !reply.Success {
		t.Fatalf("worker shutdown: %+v", reply)
	}
	select {
	case req := <-requests:
		if req["method"] != "pane.release_agent" {
			t.Fatalf("release=%#v", req)
		}
	default:
		t.Fatal("worker replied before releasing the pane")
	}
}

func TestStoppedHerdrReporterDoesNotBlockOnFullMailbox(t *testing.T) {
	stopped := make(chan struct{})
	close(stopped)
	reporter := HerdrReporter{tx: make(chan herdrSignal, 1), stopped: stopped}
	reporter.tx <- herdrSignal{kind: herdrRunStarted}
	done := make(chan struct{})
	go func() {
		defer close(done)
		reporter.RunEnded(nil, false)
		reporter.Release()
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stopped reporter blocked")
	}
}

func TestFilterHerdrClientEnvIsAllowlisted(t *testing.T) {
	got := FilterHerdrClientEnv(map[string]string{"HERDR_ENV": "1", "HERDR_PANE_ID": "p", "SECRET": "x"})
	if got["HERDR_ENV"] != "1" || got["HERDR_PANE_ID"] != "p" || len(got) != 2 {
		t.Fatalf("filtered env=%#v", got)
	}
}

func TestHerdrReporterIsInertWithoutPane(t *testing.T) {
	var reporter HerdrReporter
	if reporter.Enabled() {
		t.Fatal("default reporter enabled")
	}
	reporter.SessionStarted(true, HerdrSessionRef{})
	reporter.RunStarted()
	reporter.RunEnded(nil, false)
	reporter.RetryStarted()
	reporter.Release()
}
