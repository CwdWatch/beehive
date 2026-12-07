package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// LineWriter serializes RPC responses and asynchronous events through one
// queue so stdout preserves publication order.
type LineWriter struct {
	mu       sync.Mutex
	ready    *sync.Cond
	queue    [][]byte
	pending  int
	closed   bool
	writeErr error
	output   *bufio.Writer
}

// NewLineWriter starts the ordered stdout writer. A nil output uses stdout.
func NewLineWriter(output io.Writer) *LineWriter {
	if output == nil {
		output = os.Stdout
	}
	w := &LineWriter{output: bufio.NewWriter(output)}
	w.ready = sync.NewCond(&w.mu)
	go w.run()
	return w
}

// Write queues one JSON frame followed by LF framing.
func (w *LineWriter) Write(frame any) {
	if response, ok := frame.(map[string]any); ok && response["type"] == "response" {
		ordered := struct {
			ID      *any `json:"id,omitempty"`
			Type    any  `json:"type"`
			Command any  `json:"command"`
			Success any  `json:"success"`
			Data    *any `json:"data,omitempty"`
			Error   *any `json:"error,omitempty"`
		}{Type: response["type"], Command: response["command"], Success: response["success"]}
		if value, present := response["id"]; present {
			ordered.ID = &value
		}
		if value, present := response["data"]; present {
			ordered.Data = &value
		}
		if value, present := response["error"]; present {
			ordered.Error = &value
		}
		frame = ordered
	}
	line, err := json.Marshal(frame)
	if err != nil {
		w.mu.Lock()
		if w.writeErr == nil {
			w.writeErr = err
		}
		w.mu.Unlock()
		return
	}
	line = append(line, '\n')
	w.mu.Lock()
	if w.closed {
		if w.writeErr == nil {
			w.writeErr = errors.New("RPC line writer is closed")
		}
		w.mu.Unlock()
		return
	}
	w.queue = append(w.queue, line)
	w.pending++
	w.ready.Signal()
	w.mu.Unlock()
}

func (w *LineWriter) run() {
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closed {
			w.ready.Wait()
		}
		if len(w.queue) == 0 && w.closed {
			w.mu.Unlock()
			return
		}
		line := w.queue[0]
		w.queue[0] = nil
		w.queue = w.queue[1:]
		w.mu.Unlock()

		_, err := w.output.Write(line)
		if err == nil {
			err = w.output.Flush()
		}

		w.mu.Lock()
		if err != nil && w.writeErr == nil {
			w.writeErr = err
		}
		w.pending--
		w.ready.Broadcast()
		w.mu.Unlock()
	}
}

// Drain waits until every queued frame has been written.
func (w *LineWriter) Drain() {
	w.mu.Lock()
	for w.pending > 0 {
		w.ready.Wait()
	}
	w.mu.Unlock()
}

// DrainBounded is the signal-exit drain; it cannot delay exit indefinitely.
func (w *LineWriter) DrainBounded() {
	w.DrainWithin(2 * time.Second)
}

// DrainWithin waits until all frames are written or the budget elapses.
func (w *LineWriter) DrainWithin(budget time.Duration) {
	w.mu.Lock()
	timedOut := false
	timer := time.AfterFunc(budget, func() {
		w.mu.Lock()
		timedOut = true
		w.ready.Broadcast()
		w.mu.Unlock()
	})
	for w.pending > 0 && !timedOut {
		w.ready.Wait()
	}
	w.mu.Unlock()
	timer.Stop()
}

// Err reports the first serialization or output failure seen by the writer.
func (w *LineWriter) Err() error {
	w.mu.Lock()
	err := w.writeErr
	w.mu.Unlock()
	return err
}

// Close drains queued frames and stops the background writer.
func (w *LineWriter) Close() {
	w.mu.Lock()
	for w.pending > 0 {
		w.ready.Wait()
	}
	w.closed = true
	w.ready.Broadcast()
	w.mu.Unlock()
}

// COMPACT_FRAME_FLUSH_BUDGET is the compaction event flush budget.
const COMPACT_FRAME_FLUSH_BUDGET = 50 * time.Millisecond

const (
	sigTermExit = 143
	sigHupExit  = 129
)

// RPCOptions supplies the prepared session and replacement factory to stdio mode.
type RPCOptions struct {
	Engine           *RPCEngineHandle
	EngineFactory    RPCEngineFactory
	CWD              string
	AgentDir         string
	AutonomousConfig *core.AgentAutonomousConfig
	Input            io.Reader
	Output           io.Writer
}

// RunRPCMode serves JSON-line commands until stdin closes or a termination signal arrives.
func RunRPCMode(ctx context.Context, options RPCOptions) (int, error) {
	if options.Engine == nil || options.Engine.Engine == nil {
		return 1, errors.New("RPC mode requires an assembled session engine")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	input := options.Input
	if input == nil {
		input = os.Stdin
	}
	writer := NewLineWriter(options.Output)
	session := NewRPCSession(options.Engine, options.EngineFactory, writer)
	state := &RPCState{
		Session:    session,
		Writer:     writer,
		CWD:        options.CWD,
		AgentDir:   options.AgentDir,
		Autonomous: core.CreateAutonomousRuntimeState(options.AutonomousConfig, nil),
		LastGoal:   options.Engine.Engine.GoalState(),
	}
	serveBackgroundBashWakes(ctx, state)
	go warmRPCModelCache(options.AgentDir)

	signals := make(chan os.Signal, 2)
	signal.Notify(signals)
	defer signal.Stop(signals)
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- serveRPCStdin(serveCtx, input, state) }()

	for {
		select {
		case err := <-served:
			state.QueuePumpMu.Lock()
			disposeErr := session.Dispose(context.Background())
			state.QueuePumpMu.Unlock()
			writer.Drain()
			writer.Close()
			if err != nil {
				return 1, err
			}
			if disposeErr != nil {
				return 1, disposeErr
			}
			if err := writer.Err(); err != nil {
				return 1, err
			}
			return 0, nil
		case received := <-signals:
			exitCode := 0
			switch received.String() {
			case "terminated":
				exitCode = sigTermExit
			case "hangup":
				exitCode = sigHupExit
			default:
				continue
			}
			cancel()
			if closer, ok := input.(io.Closer); ok {
				if err := closer.Close(); err != nil {
					slog.Warn("failed to close RPC input after signal", "error", err)
				}
			}
			session.FireShutdown()
			unlock := session.ReplacementLease()
			session.RetirePumps()
			handle, releaseHandle := session.HandleLease()
			if handle != nil && handle.Engine != nil && handle.Engine.Session != nil && handle.Engine.Session.Agent != nil {
				handle.Engine.Session.Agent.Abort()
			}
			releaseHandle()
			disposeErr := session.Dispose(context.Background())
			unlock()
			writer.DrainBounded()
			if disposeErr != nil {
				return exitCode, disposeErr
			}
			if err := writer.Err(); err != nil {
				return exitCode, err
			}
			return exitCode, nil
		case <-ctx.Done():
			cancel()
			if closer, ok := input.(io.Closer); ok {
				if err := closer.Close(); err != nil {
					slog.Warn("failed to close RPC input after cancellation", "error", err)
				}
			}
			session.FireShutdown()
			unlock := session.ReplacementLease()
			session.RetirePumps()
			handle, releaseHandle := session.HandleLease()
			if handle != nil && handle.Engine != nil && handle.Engine.Session != nil && handle.Engine.Session.Agent != nil {
				handle.Engine.Session.Agent.Abort()
			}
			releaseHandle()
			disposeErr := session.Dispose(context.Background())
			unlock()
			writer.DrainBounded()
			if disposeErr != nil {
				return 1, disposeErr
			}
			if err := writer.Err(); err != nil {
				return 1, err
			}
			return 1, ctx.Err()
		}
	}
}

func warmRPCModelCache(agentDir string) {
	auth := core.NewFileAuthStorage(agentDir, core.NoOAuth{})
	registry := core.NewFileModelRegistry(auth, filepath.Join(agentDir, "models.json"))
	registry.RefreshAvailableModels()
	if err := registry.GetError(); err != nil {
		slog.Error("failed to warm RPC model cache", "error", *err)
	}
}

func serveRPCStdin(ctx context.Context, input io.Reader, state *RPCState) error {
	reader := bufio.NewReader(input)
	var handlers sync.WaitGroup
	var promptTail chan struct{}
	for {
		if ctx.Err() != nil {
			break
		}
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			break
		}
		if strings.TrimSpace(line) != "" {
			parsed := RPCParseLine(line)
			if parsed.ParseError != nil {
				state.Writer.Write(parsed.ParseError)
			} else if parsed.Command != nil {
				command := *parsed.Command
				var previous <-chan struct{}
				var done chan struct{}
				if command.Command == "prompt" {
					previous = promptTail
					done = make(chan struct{})
					promptTail = done
				}
				handlers.Add(1)
				go func(command RPCCommand, previous <-chan struct{}, done chan struct{}) {
					defer handlers.Done()
					if done != nil {
						defer close(done)
					}
					if previous != nil {
						select {
						case <-previous:
						case <-ctx.Done():
							return
						}
					}
					if ctx.Err() != nil {
						return
					}
					if command.Command == "prompt" {
						state.Session.SetPromptResponsePending(true)
					}
					state.Writer.Write(handleRPCCommand(ctx, state, command))
					if command.Command == "prompt" {
						state.Session.FlushConnectionEvents()
					}
				}(command, previous, done)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	handlers.Wait()
	return nil
}
