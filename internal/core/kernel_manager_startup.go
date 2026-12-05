package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const protocolReadyTimeout = 30 * time.Second
const maxProtocolLineBytes = 32 * 1024 * 1024
const maxKernelStderrChars = 8 * 1024

type protocolFrameWriter struct {
	mu     sync.Mutex
	writer io.WriteCloser
}

func (w *protocolFrameWriter) write(frame []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.writer.Write(append(frame, '\n')); err != nil {
		return err
	}
	return nil
}

func (i *Inner) doStart(options KernelStartOptions) error {
	if options.Signal != nil && options.Signal.IsAborted() {
		return fmt.Errorf("kernel start aborted")
	}
	generation := i.currentGeneration()
	python := options.Python
	if python == nil {
		python = i.options.Python
	}
	if python == nil {
		project := i.options.Cwd
		if project == nil {
			if cwd, e := os.Getwd(); e == nil {
				project = &cwd
			}
		}
		resolveOpts := EnsureKernelPythonOptions{PythonSkills: i.options.PythonSkills, OnProgress: options.OnBootstrapProgress}
		var resolved string
		var err error
		if project != nil {
			resolved, err = EnsureKernelPythonForProject(resolveOpts, *project)
		} else {
			resolved, err = EnsureKernelPython(resolveOpts)
		}
		if err != nil {
			return err
		}
		python = &resolved
	}
	if strings.TrimSpace(*python) == "" {
		return fmt.Errorf("kernel Python executable is empty")
	}
	cmd := exec.Command(*python, "-P", "-s", "-m", "rlm.repl")
	SetNoWindow(cmd)
	if i.options.Cwd != nil {
		cmd.Dir = *i.options.Cwd
	}
	env := InheritedPythonEnv()
	for key, value := range i.options.Env {
		env[key] = value
	}
	env["BEEHIVE_KERNEL_OWNER_PID"] = strconv.Itoa(os.Getpid())
	SanitizePythonEnv(env)
	cmd.Env = make([]string, 0, len(env))
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	child := &ChildHandle{cmd: cmd, stdin: stdin, pid: cmd.Process.Pid, generation: generation}
	i.childMu.Lock()
	i.child = child
	i.childMu.Unlock()
	i.resolvedPython = python
	writer := &protocolFrameWriter{writer: stdin}
	i.guardedMu.Lock()
	i.writeProtocolFrame = func(frame json.RawMessage) error { return writer.write(frame) }
	starting := i.guarded.lifecycle.startingMut()
	ready := make(chan ProtocolReadyResult, 1)
	if starting != nil {
		starting.readyTx = ready
	}
	i.guardedMu.Unlock()
	go i.readProtocol(stdout, generation, ready)
	go i.readStderr(stderr, generation)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait(); close(i.kernelExit) }()
	timer := time.NewTimer(protocolReadyTimeout)
	defer timer.Stop()
	select {
	case result := <-ready:
		if result.err != nil {
			return i.failStart(child, result.err)
		}
		if result.protocol != int64(REPLProtocolVersion) {
			return i.failStart(child, fmt.Errorf("kernel protocol version mismatch: got %d, expected %d", result.protocol, REPLProtocolVersion))
		}
		if i.startStale(generation) {
			return i.failStart(child, fmt.Errorf("kernel start superseded"))
		}
		i.guardedMu.Lock()
		if i.guarded.lifecycle.startingMut() != nil {
			i.guarded.lifecycle.transition(lifecycleRunningValue())
		}
		i.guardedMu.Unlock()
		return nil
	case err := <-exited:
		if err == nil {
			err = fmt.Errorf("kernel exited before protocol ready")
		}
		return i.failStart(child, err)
	case <-timer.C:
		return i.failStart(child, fmt.Errorf("timed out waiting for kernel protocol ready"))
	case <-i.kernelExit:
		return i.failStart(child, fmt.Errorf("kernel exited before protocol ready"))
	case <-signalCancelled(options.Signal):
		return i.failStart(child, fmt.Errorf("kernel start aborted"))
	}
}
func signalCancelled(signal *AbortSignal) <-chan struct{} {
	if signal == nil {
		return nil
	}
	return signal.Cancelled()
}
func (i *Inner) readProtocol(reader io.Reader, generation uint64, ready chan<- ProtocolReadyResult) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), maxProtocolLineBytes)
	for scanner.Scan() {
		line := scanner.Text()
		event, err := ParseEvent(line)
		if err != nil {
			i.failProtocolFrame(generation, err.Error())
			continue
		}
		if event.Kind == "ready" {
			select {
			case ready <- ProtocolReadyResult{protocol: event.Protocol}:
			default:
			}
			continue
		}
		i.handleEvent(event)
	}
	if err := scanner.Err(); err != nil {
		i.failProtocolFrame(generation, err.Error())
	}
}
func (i *Inner) readStderr(reader io.Reader, generation uint64) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		i.guardedMu.Lock()
		i.stderr.Push(line+"\n", maxKernelStderrChars)
		i.guardedMu.Unlock()
	}
	if err := scanner.Err(); err != nil {
		i.appendDiagnostic("kernel stderr reader: " + err.Error())
	}
	_ = generation
}
func (i *Inner) failStart(child *ChildHandle, cause error) error {
	i.childMu.Lock()
	if i.child == child {
		i.child = nil
	}
	i.childMu.Unlock()
	if child.stdin != nil {
		_ = child.stdin.Close()
	}
	if child.cmd != nil && child.cmd.Process != nil {
		_ = child.cmd.Process.Kill()
		_, _ = child.cmd.Process.Wait()
	}
	return fmt.Errorf("kernel start failed: %w", cause)
}
