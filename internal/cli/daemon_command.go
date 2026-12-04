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
	payload := map[string]any{"type": "command", "command": command, "args": p.Positionals}
	b, _ := json.Marshal(payload)
	c, e := net.DialTimeout("unix", p.SocketPath, 3*time.Second)
	if e != nil {
		return e
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	if _, e = c.Write(append(b, '\n')); e != nil {
		return e
	}
	line := make([]byte, 4*1024*1024)
	n, e := c.Read(line)
	if e != nil {
		return e
	}
	var response map[string]any
	if e = json.Unmarshal(line[:n], &response); e != nil {
		return e
	}
	if ok, exists := response["success"].(bool); exists && !ok {
		if msg, ok := response["error"].(string); ok {
			return fmt.Errorf("%s", msg)
		}
	}
	data, _ := json.MarshalIndent(response["data"], "", "  ")
	if p.JSON {
		fmt.Println(string(data))
	} else {
		fmt.Println(strings.TrimSpace(string(data)))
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
