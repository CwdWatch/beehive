package daemon

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestMissingChildSettlesPromptly(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	notices := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			line, _ := bufio.NewReader(conn).ReadString('\n')
			cmd, err := ParseDaemonCommandLine(line)
			if err == nil && cmd.Type == "follow_up" {
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
				notices <- struct{}{}
			} else {
				fmt.Fprintln(conn, `{"id":"link-1","success":false,"error":"Unknown active session: gone"}`)
			}
			conn.Close()
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	host.Register(ChildRecord{ChildID: "child", ActiveSessionID: "gone", SessionName: "kid", rlmChildRecordExtra: rlmChildRecordExtra{promptAdmitted: true}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { host.watchChildSettle(ctx, "child"); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("missing child remained running without a failure notice")
	}
	select {
	case <-notices:
	default:
		t.Fatal("missing child failure was not delivered")
	}
	if got := host.Find("child").State.Status(); got != "error" {
		t.Fatalf("status = %s, want error", got)
	}
}
