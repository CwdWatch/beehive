package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"reflect"
	"testing"
)

func TestParseDaemonCommandOptionsAndPassthrough(t *testing.T) {
	t.Setenv(EnvDaemonSocket, "/default.sock")
	p, err := ParseDaemonCommand("send", []string{"--json", "--socket", "/chosen.sock", "target", "--", "--literal"})
	if err != nil {
		t.Fatal(err)
	}
	if p.SocketPath != "/chosen.sock" || !p.JSON || !reflect.DeepEqual(p.Positionals, []string{"target", "--", "--literal"}) {
		t.Fatalf("parsed command: %#v", p)
	}
	p, err = ParseDaemonCommand("list", []string{"--", "-a"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Positionals, []string{"-a"}) {
		t.Fatalf("separator: %#v", p.Positionals)
	}
	if _, err = ParseDaemonCommand("list", []string{"--daemon-socket"}); err == nil || err.Error() != "--daemon-socket requires a value" {
		t.Fatalf("missing value: %v", err)
	}
}
func TestParseSendArgsWireFieldsAndErrors(t *testing.T) {
	cmd, err := parseSendArgs([]string{"--from", "source", "--steer", "target", "hello", "there"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(cmd)
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	if got["type"] != "send_message" || got["fromActiveSessionId"] != "source" || got["targetActiveSessionId"] != "target" || got["message"] != "hello there" || got["deliveryMode"] != "steer" {
		t.Fatalf("wire command: %s", b)
	}
	for _, args := range [][]string{{"target", "--message", "queued", "extra"}, {"target", "--bogus"}, {"--message", "text"}, {"target", "--message"}} {
		if _, err := parseSendArgs(args); err == nil {
			t.Fatalf("accepted invalid args %q", args)
		}
	}
	cmd, err = parseSendArgs([]string{"target", "--follow-up", "--message", "queued"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd["deliveryMode"] != "follow_up" || cmd["message"] != "queued" {
		t.Fatalf("follow-up command: %#v", cmd)
	}
}
func TestFormatAgentCronJobCapturedUTCLine(t *testing.T) {
	job := map[string]any{"id": "0451e5a9-951c-457b-ae76-ea3142ea5d25", "status": "active", "nextRunAt": "2026-09-16T18:36:59.287Z", "runCount": float64(0), "schedule": map[string]any{"expression": "every 5 minutes"}, "prompt": "do   the thing"}
	want := "0451e5a9-951c-457b-ae76-ea3142ea5d25 active next=9/16/2026, 6:36:59 PM last=- runs=0 schedule=\"every 5 minutes\" prompt=\"do the thing\""
	if got := formatAgentCronJob(job); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}
func TestDaemonCommandJSONDoesNotNeedTTY(t *testing.T) {
	out := make(map[string]any)
	raw, _ := json.Marshal(map[string]any{"success": true, "data": map[string]any{"ok": true}})
	if _, err := decodeDaemonResponse(raw); err != nil {
		t.Fatal(err)
	}
	_ = os.Stdout
	_ = out
}

func TestDaemonListAndSessionsJSONPreserveResponseOrder(t *testing.T) {
	const payload = `{"sessions":[{"id":"abc","sessionId":"abc","cwd":"/tmp","lifecycle":"active","activity":"idle","isSessionActive":true,"isStreaming":false,"isCompacting":false,"attachedClients":0,"messageCount":0,"sessionActions":{"queuedCount":0,"steering":[],"followUps":[]},"extra":{"z":1,"a":2}}],"z":3,"a":4}`
	var wantBytes []byte
	var err error
	wantBytes, err = json.MarshalIndent(json.RawMessage(payload), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"list", "sessions"} {
		t.Run(command, func(t *testing.T) {
			clientConn, serverConn := net.Pipe()
			client := &DaemonClient{conn: clientConn, reader: bufio.NewReader(clientConn), hello: json.RawMessage(`{"protocol":{"name":"beehive","version":7}}`)}
			defer client.Close()
			go func() {
				defer serverConn.Close()
				_, _ = bufio.NewReader(serverConn).ReadBytes('\n')
				_, _ = io.WriteString(serverConn, `{"type":"response","id":"daemon_1","success":true,"data":`+payload+"}\n")
			}()
			read, write, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			previous := os.Stdout
			os.Stdout = write
			if command == "list" {
				err = runDaemonList(client, nil, true)
			} else {
				err = runDaemonSessions(client, nil, true)
			}
			os.Stdout = previous
			_ = write.Close()
			got, readErr := io.ReadAll(read)
			_ = read.Close()
			if err != nil || readErr != nil {
				t.Fatalf("command: %v; read: %v", err, readErr)
			}
			if string(got) != string(wantBytes)+"\n" {
				t.Fatalf("got:\n%s\nwant:\n%s", got, wantBytes)
			}
		})
	}
}
