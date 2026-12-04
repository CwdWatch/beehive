package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/daemon"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type ParsedDaemonCommand struct {
	SocketPath  string
	JSON        bool
	Positionals []string
	Help        bool
}

func ParseDaemonCommand(command string, args []string) (ParsedDaemonCommand, error) {
	p := ParsedDaemonCommand{SocketPath: DefaultDaemonSocketPath()}
	pass := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if pass {
			p.Positionals = append(p.Positionals, a)
			continue
		}
		if a == "--" {
			if command == "cron" || command == "send" {
				p.Positionals = append(p.Positionals, a)
			}
			pass = true
			continue
		}
		if a == "--help" || a == "-h" {
			p.Help = true
			return p, nil
		}
		if a == "--socket" || a == "--daemon-socket" {
			i++
			if i >= len(args) {
				return p, fmt.Errorf("%s requires a value", a)
			}
			p.SocketPath = NormalizeSocketPath(args[i])
			continue
		}
		if a == "--json" {
			p.JSON = true
			continue
		}
		p.Positionals = append(p.Positionals, a)
	}
	return p, nil
}
func RunDaemonCommand(command string, args []string) error {
	p, e := ParseDaemonCommand(command, args)
	if e != nil {
		return e
	}
	if p.Help {
		return nil
	}
	fields := map[string]any{"type": command}
	pos := []string{}
	for _, arg := range p.Positionals {
		if arg == "--all" || arg == "-a" {
			fields["all"] = true
		} else {
			pos = append(pos, arg)
		}
	}
	switch command {
	case "list", "sessions":
		fields["type"] = "list"
		if command == "sessions" {
			fields["includeClientOwned"] = true
		}
	case "kill":
		if len(pos) < 1 {
			return fmt.Errorf("Missing agent id or name")
		}
		fields["activeSessionId"] = pos[0]
	case "rename":
		if len(pos) < 2 {
			return fmt.Errorf("Missing agent id or name")
		}
		fields["type"] = "rename"
		fields["activeSessionId"] = pos[0]
		fields["name"] = pos[1]
	case "send":
		if len(pos) < 2 {
			return fmt.Errorf("send requires an agent and message")
		}
		fields["type"] = "send_message"
		fields["activeSessionId"] = pos[0]
		fields["message"] = strings.Join(pos[1:], " ")
	case "cron":
		fields["type"] = "cron_list"
	default:
		return fmt.Errorf("Unknown daemon command: %s", command)
	}
	c, e := ConnectDaemonClient(p.SocketPath)
	if e != nil {
		return e
	}
	defer c.Close()
	raw, e := c.Request(fields)
	if e != nil {
		return e
	}
	var response map[string]json.RawMessage
	if e = json.Unmarshal(raw, &response); e != nil {
		return e
	}
	var ok bool
	_ = json.Unmarshal(response["ok"], &ok)
	if !ok {
		var msg string
		_ = json.Unmarshal(response["error"], &msg)
		if msg == "" {
			msg = "daemon command failed"
		}
		return fmt.Errorf("%s", msg)
	}
	data := response["data"]
	if p.JSON {
		var v any
		if json.Unmarshal(data, &v) == nil {
			pretty, _ := json.MarshalIndent(v, "", "  ")
			fmt.Println(string(pretty))
		} else {
			fmt.Println(string(data))
		}
	} else {
		var v any
		if json.Unmarshal(data, &v) == nil {
			fmt.Println(v)
		} else {
			fmt.Println(string(data))
		}
	}
	return nil
}
func RunDaemonCommandCLI(command string, args []string) int {
	if e := RunDaemonCommand(command, args); e != nil {
		fmt.Fprintln(os.Stderr, "Error:", e)
		return 1
	}
	return 0
}

func RunDaemonMode(args []string) int {
	socket := DefaultDaemonSocketPath()
	for i := 0; i < len(args); i++ {
		if args[i] == "--daemon-socket" && i+1 < len(args) {
			i++
			socket = args[i]
		}
	}
	agent := GetAgentDir()
	if agent == "" {
		agent = filepath.Dir(socket)
	}
	s, e := daemon.NewSupervisor(daemon.SupervisorOptions{SocketPath: socket, AgentDir: agent})
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e = s.Run(ctx); e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	return 0
}
