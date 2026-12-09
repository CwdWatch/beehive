package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChildFailureNoticeAfterEarlierReply(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan ParsedDaemonCommand, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
		line, _ := bufio.NewReader(conn).ReadString('\n')
		cmd, err := ParseDaemonCommandLine(line)
		if err == nil {
			commands <- cmd
		}
		fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
	}()
	failure := "provider failed after reply"
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	host.Register(ChildRecord{ChildID: "child", SessionName: "kid", State: ReseededRunState(RunVerdict{Kind: "error", Text: &failure}), rlmChildRecordExtra: rlmChildRecordExtra{repliedSinceTask: true}})
	if !host.deliverSettleNotice(host.Find("child")) {
		t.Fatal("delivery failed")
	}
	select {
	case cmd := <-commands:
		var payload map[string]any
		if err := json.Unmarshal(cmd.Command, &payload); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(fmt.Sprint(payload["message"]), failure) {
			t.Fatalf("failure missing from notice: %v", payload)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("failure after earlier reply was silently suppressed")
	}
}
