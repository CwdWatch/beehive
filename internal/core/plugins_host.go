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
	python    string
	dirs      []string
	env       []string
	gateOnce  sync.Once
	gate      chan struct{}
	closeOnce sync.Once
	closed    chan struct{}
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	lines     *bufio.Reader
	next      uint64
}

func NewPluginHost(projectCwd *string) *PluginHost {
	return &PluginHost{python: PluginPython(), dirs: PluginDirs(projectCwd)}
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
func (h *PluginHost) exchangeGate() chan struct{} {
	h.gateOnce.Do(func() {
		h.gate = make(chan struct{}, 1)
		h.closed = make(chan struct{})
	})
	return h.gate
}

func (h *PluginHost) call(parent context.Context, method string, params any, label string, timeout time.Duration) (json.RawMessage, error) {
	return h.callWithUsage(parent, method, params, label, timeout, nil)
}
func (h *PluginHost) callWithUsage(parent context.Context, method string, params any, label string, timeout time.Duration, usage *PlanUsageSource) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	contextError := func() error {
		if err := parent.Err(); err != nil {
			return err
		}
		return &PluginRouteError{fmt.Sprintf("%s timed out after %.1fs", label, timeout.Seconds())}
	}
	gate := h.exchangeGate()
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-h.closed:
		return nil, os.ErrClosed
	case <-ctx.Done():
		return nil, contextError()
	}
	select {
	case <-h.closed:
		return nil, os.ErrClosed
	default:
	}
	if ctx.Err() != nil {
		return nil, contextError()
	}
	if h.cmd == nil {
		if err := h.start(); err != nil {
			return nil, &PluginRouteError{err.Error()}
		}
	}
	h.next++
	b, err := json.Marshal(map[string]any{"id": h.next, "method": method, "params": params})
	if err != nil {
		return nil, &PluginRouteError{fmt.Sprintf("plugin request could not be encoded: %v", err)}
	}
	type result struct {
		value json.RawMessage
		err   error
	}
	ch := make(chan result, 1)
	stdin, lines := h.stdin, h.lines
	go func() {
		if _, err := stdin.Write(append(b, '\n')); err != nil {
			ch <- result{err: err}
			return
		}
		for {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				ch <- result{err: err}
				return
			}
			var reply struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					Provider string `json:"provider"`
				} `json:"params"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
					Plugin  string `json:"plugin"`
				} `json:"error"`
			}
			if err = json.Unmarshal(line, &reply); err != nil {
				ch <- result{err: err}
				return
			}
			if reply.Method == "usage" {
				var value *PlanUsage
				if usage != nil {
					value, err = usage.Usage(reply.Params.Provider)
				}
				response := map[string]any{"id": reply.ID, "result": value}
				if err != nil {
					delete(response, "result")
					response["error"] = err.Error()
				}
				encoded, marshalErr := json.Marshal(response)
				if marshalErr == nil {
					_, marshalErr = stdin.Write(append(encoded, '\n'))
				}
				if marshalErr != nil {
					ch <- result{err: marshalErr}
					return
				}
				continue
			}
			if reply.Error != nil {
				err = fmt.Errorf("%s %s failed: %s", label, reply.Error.Plugin, reply.Error.Message)
			}
			ch <- result{value: reply.Result, err: err}
			return
		}

	}()
	select {
	case reply := <-ch:
		select {
		case <-h.closed:
			h.stop()
			return nil, os.ErrClosed
		default:
		}
		if ctx.Err() != nil {
			h.stop()
			return nil, contextError()
		}
		if reply.err != nil {
			h.stop()
			return nil, &PluginRouteError{fmt.Sprintf("plugin host failed: %v", reply.err)}
		}
		return reply.value, nil
	case <-h.closed:
		h.stop()
		return nil, os.ErrClosed
	case <-ctx.Done():
		h.stop()
		return nil, contextError()
	}
}

func (h *PluginHost) stop() {
	if h.cmd != nil {
		_ = h.stdin.Close()
		_ = h.cmd.Process.Kill()
		_ = h.cmd.Wait()
		h.cmd, h.stdin, h.lines = nil, nil, nil
	}
}

// Close stops the persistent plugin host process owned by a session engine.
func (h *PluginHost) Close() {
	gate := h.exchangeGate()
	h.closeOnce.Do(func() { close(h.closed) })
	gate <- struct{}{}
	defer func() { <-gate }()
	h.stop()
}
func (h *PluginHost) Route(ctx context.Context, req RouteRequest, usage *PlanUsageSource) (string, error) {
	var r struct {
		Model string `json:"model"`
	}
	b, e := h.callWithUsage(ctx, "route", req, "router plugin", ROUTE_TIMEOUT, usage)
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
	b, e := h.call(context.Background(), "hook", map[string]any{"hook": hook, "context": contextValue}, hook+" hook plugin", HOOK_TIMEOUT)
	if e != nil {
		return HookAnswer{}, e
	}
	var a HookAnswer
	e = json.Unmarshal(b, &a)
	return a, e
}
