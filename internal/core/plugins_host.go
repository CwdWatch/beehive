package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

const ROUTE_TIMEOUT = 5 * time.Second
const HOOK_TIMEOUT = 2 * time.Second

type RouteSession struct {
	ActiveID   string  `json:"active_id"`
	SessionID  string  `json:"session_id"`
	CWD        string  `json:"cwd"`
	Name       *string `json:"name"`
	Depth      uint32  `json:"depth"`
	IsSubagent bool    `json:"is_subagent"`
}
type RouteTurn struct {
	EstimatedInputTokens uint64 `json:"estimated_input_tokens"`
	HasImages            bool   `json:"has_images"`
}
type RouteRequest struct {
	Model     string       `json:"model"`
	Session   RouteSession `json:"session"`
	Turn      RouteTurn    `json:"turn"`
	Available []string     `json:"available"`
}
type PluginRouteError struct{ Message string }

func (e *PluginRouteError) Error() string { return e.Message }

type HookAnswer struct {
	Results []json.RawMessage `json:"results"`
	Errors  []string          `json:"errors"`
}
type PluginHost struct {
	python string
	dirs   []string
	env    []string
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  *bufio.Reader
	next   uint64
}

func NewPluginHost(projectCwd *string) *PluginHost {
	return &PluginHost{python: pluginPython(), dirs: PluginDirs(projectCwd)}
}
func NewPluginHostWithPython(python string, dirs, env []string) *PluginHost {
	return &PluginHost{python: python, dirs: dirs, env: env}
}
func (h *PluginHost) start() error {
	args := []string{"-m", "beehive_plugin.host", "serve"}
	for _, d := range h.dirs {
		args = append(args, "--dir", d)
	}
	c := exec.Command(h.python, args...)
	c.Env = append(os.Environ(), h.env...)
	out, e := c.StdoutPipe()
	if e != nil {
		return e
	}
	in, e := c.StdinPipe()
	if e != nil {
		return e
	}
	if e = c.Start(); e != nil {
		return fmt.Errorf("plugin host could not start (%s): %w", h.python, e)
	}
	h.cmd = c
	h.stdin = in
	h.lines = bufio.NewReader(out)
	h.next = 0
	return nil
}
func (h *PluginHost) call(method string, params any, label string, timeout time.Duration) (json.RawMessage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cmd == nil {
		if e := h.start(); e != nil {
			return nil, &PluginRouteError{e.Error()}
		}
	}
	h.next++
	id := h.next
	b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	_, e := fmt.Fprintln(h.stdin, string(b))
	if e != nil {
		h.stop()
		return nil, &PluginRouteError{fmt.Sprintf("plugin host failed: %v", e)}
	}
	ch := make(chan struct {
		v json.RawMessage
		e error
	}, 1)
	go func() {
		line, e := h.lines.ReadBytes('\n')
		if e != nil {
			ch <- struct {
				v json.RawMessage
				e error
			}{nil, e}
			return
		}
		var m struct {
			ID     uint64          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
				Plugin  string `json:"plugin"`
			} `json:"error"`
		}
		e = json.Unmarshal(line, &m)
		if e == nil && m.Error != nil {
			e = fmt.Errorf("%s %s failed: %s", label, m.Error.Plugin, m.Error.Message)
		}
		ch <- struct {
			v json.RawMessage
			e error
		}{m.Result, e}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	select {
	case r := <-ch:
		if r.e != nil {
			h.stop()
			return nil, &PluginRouteError{fmt.Sprintf("plugin host failed: %v", r.e)}
		}
		return r.v, nil
	case <-ctx.Done():
		h.stop()
		return nil, &PluginRouteError{fmt.Sprintf("%s timed out after %.1fs", label, timeout.Seconds())}
	}
}
func (h *PluginHost) stop() {
	if h.cmd != nil {
		_ = h.cmd.Process.Kill()
		_, _ = h.cmd.Process.Wait()
		h.cmd = nil
	}
}

// Close stops the persistent plugin host process owned by a session engine.
func (h *PluginHost) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stop()
}
func (h *PluginHost) Route(req RouteRequest, usage *PlanUsageSource) (string, error) {
	var r struct {
		Model string `json:"model"`
	}
	b, e := h.call("route", req, "router plugin", ROUTE_TIMEOUT)
	if e != nil {
		return "", e
	}
	if e = json.Unmarshal(b, &r); e != nil || r.Model == "" {
		return "", &PluginRouteError{"plugin host reply has no model"}
	}
	return r.Model, nil
}
func (h *PluginHost) RunHook(hook string, contextValue any) (HookAnswer, error) {
	if pluginFingerprint(h.dirs) == "[]" {
		return HookAnswer{}, nil
	}
	b, e := h.call("hook", map[string]any{"hook": hook, "context": contextValue}, hook+" hook plugin", HOOK_TIMEOUT)
	if e != nil {
		return HookAnswer{}, e
	}
	var a HookAnswer
	e = json.Unmarshal(b, &a)
	return a, e
}
